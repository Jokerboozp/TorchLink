package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"iot-platform/internal/model"
	"iot-platform/internal/parser"
	"iot-platform/internal/protocolworker"
	"iot-platform/pkg/protocolsdk"

	"go.yaml.in/yaml/v3"
)

type protocolPackageManifestV2 struct {
	SchemaVersion    int                           `yaml:"schemaVersion" json:"schemaVersion"`
	ID               string                        `yaml:"id" json:"id"`
	Name             string                        `yaml:"name" json:"name"`
	Version          string                        `yaml:"version" json:"version"`
	Transport        string                        `yaml:"transport" json:"transport"`
	PayloadFormat    string                        `yaml:"payloadFormat" json:"payloadFormat"`
	Runtime          string                        `yaml:"runtime" json:"runtime"`
	DeviceCategory   string                        `yaml:"deviceCategory" json:"deviceCategory,omitempty"`
	Entrypoints      map[string]string             `yaml:"entrypoints" json:"entrypoints"`
	Checksums        map[string]string             `yaml:"checksums" json:"checksums,omitempty"`
	Capabilities     []string                      `yaml:"capabilities" json:"capabilities"`
	Description      string                        `yaml:"description" json:"description"`
	Properties       []protocolsdk.PropertyDef     `yaml:"properties" json:"properties,omitempty"`
	FaultCodes       map[string]string             `yaml:"faultCodes" json:"faultCodes,omitempty"`
	Samples          []protocolsdk.Sample          `yaml:"samples" json:"samples,omitempty"`
	OperationSamples []protocolsdk.OperationSample `yaml:"operationSamples" json:"operationSamples,omitempty"`
}

const maxProtocolPackageV2 = int64(64 << 20)
const maxProtocolPackageExpandedV2 = int64(128 << 20)

func (s *Server) uploadProtocolPackageV2(w http.ResponseWriter, r *http.Request) {
	if !s.protocolCodeAllowed(r) {
		problem(w, 403, "Go 协议源码与制品仅限平台管理员上传；业务租户请使用已发布协议")
		return
	}
	ctx, cancel := responseContext(w, r, 15*time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, maxProtocolPackageV2+(1<<20))
	if err := r.ParseMultipartForm(maxProtocolPackageV2 + 1<<20); err != nil {
		problem(w, 400, "invalid protocol package upload")
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("package")
	if err != nil {
		file, header, err = r.FormFile("file")
	}
	if err != nil {
		problem(w, 422, "package is required")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxProtocolPackageV2+1))
	if err != nil || len(data) == 0 || int64(len(data)) > maxProtocolPackageV2 {
		problem(w, 422, "protocol package must be between 1 byte and 64 MiB")
		return
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		problem(w, 422, "protocol package must be a ZIP file")
		return
	}
	entries, err := inspectProtocolPackageV2(reader)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	var manifest protocolPackageManifestV2
	if jsonData, ok := entries["manifest.json"]; ok && len(jsonData) > 0 {
		if err = json.Unmarshal(jsonData, &manifest); err != nil {
			problem(w, 422, "manifest.json is invalid: "+err.Error())
			return
		}
		if manifest.SchemaVersion == 0 {
			manifest.SchemaVersion = 1
		}
		// Normalize os/arch keys (proto-pack) into os-arch keys used internally.
		if len(manifest.Entrypoints) > 0 {
			normalized := make(map[string]string, len(manifest.Entrypoints))
			for k, v := range manifest.Entrypoints {
				normalized[strings.ReplaceAll(k, "/", "-")] = v
			}
			manifest.Entrypoints = normalized
		}
		if len(manifest.Checksums) > 0 {
			normalized := make(map[string]string, len(manifest.Checksums))
			for k, v := range manifest.Checksums {
				normalized[strings.ReplaceAll(k, "/", "-")] = v
			}
			manifest.Checksums = normalized
		}
	} else {
		manifestData, ok := entries["manifest.yaml"]
		if !ok {
			manifestData = entries["manifest.yml"]
		}
		if len(manifestData) == 0 {
			problem(w, 422, "manifest.json or manifest.yaml is required at the package root")
			return
		}
		if err = yaml.Unmarshal(manifestData, &manifest); err != nil {
			problem(w, 422, "manifest.yaml is invalid: "+err.Error())
			return
		}
	}
	protocolID := strings.TrimSpace(r.PathValue("id"))
	if protocolID == "" {
		protocolID = strings.TrimSpace(manifest.ID)
	}
	if err = validateProtocolManifestV2(protocolID, manifest); err != nil {
		problem(w, 422, err.Error())
		return
	}
	s.installProtocolPackageV2(w, r, data, entries, manifest, header.Filename, nil)
}

// Source and prebuilt uploads share validation, immutable storage and binding.
func (s *Server) installProtocolPackageV2(w http.ResponseWriter, r *http.Request, data []byte, entries map[string][]byte, manifest protocolPackageManifestV2, filename string, buildInfo map[string]any) {
	protocolID := manifest.ID
	publish, err := formBoolStrict(r, "publish", false)
	if err != nil {
		problem(w, 422, err.Error())
		return
	}
	productID := strings.TrimSpace(r.FormValue("productId"))
	if productID != "" {
		if !publish {
			problem(w, 422, "a product can only be bound when publish=true")
			return
		}
		if _, productErr := s.engine.Repo.GetProduct(r.Context(), claims(r).TenantID, productID); productErr != nil {
			problem(w, 422, "productId does not reference an existing product")
			return
		}
	}
	targetPlatform := runtime.GOOS + "-" + runtime.GOARCH
	entrypoint := filepath.ToSlash(strings.TrimSpace(manifest.Entrypoints[targetPlatform]))
	worker, ok := entries[entrypoint]
	if !ok || len(worker) == 0 {
		problem(w, 422, "package does not contain an entrypoint for "+targetPlatform)
		return
	}
	workerDigest := sha256.Sum256(worker)
	expectedSum := strings.TrimSpace(manifest.Checksums[targetPlatform])
	if len(manifest.Checksums) > 0 && expectedSum == "" {
		problem(w, 422, "missing binary sha256 checksum for "+targetPlatform)
		return
	}
	if expectedSum != "" && !strings.EqualFold(expectedSum, hex.EncodeToString(workerDigest[:])) {
		problem(w, 422, "binary sha256 checksum mismatch for "+targetPlatform)
		return
	}
	for plat, ep := range manifest.Entrypoints {
		if want := strings.TrimSpace(manifest.Checksums[plat]); want != "" {
			if bin, exists := entries[filepath.ToSlash(strings.TrimSpace(ep))]; exists {
				sum := sha256.Sum256(bin)
				if !strings.EqualFold(want, hex.EncodeToString(sum[:])) {
					problem(w, 422, "binary sha256 checksum mismatch for "+plat)
					return
				}
			}
		}
	}
	tenant, now := claims(r).TenantID, time.Now().UnixMilli()
	if _, getErr := s.engine.Repo.GetProtocolRelease(r.Context(), tenant, protocolID, manifest.Version); getErr == nil {
		problem(w, 409, "protocol release already exists")
		return
	}
	root, err := filepath.Abs(s.cfg.DataDir)
	if err != nil {
		s.fail(w, r, err, "resolve protocol data directory")
		return
	}
	directory := filepath.Join(root, "protocol-releases", tenant, protocolID, manifest.Version)
	if err = os.MkdirAll(directory, 0o700); err != nil {
		s.fail(w, r, err, "create protocol release directory")
		return
	}
	packagePath := filepath.Join(directory, "package.zip")
	workerName := "artifact"
	if runtime.GOOS == "windows" {
		workerName += ".exe"
	}
	workerPath := filepath.Join(directory, workerName)
	if err = writeExclusiveFile(packagePath, data, 0o600); err != nil {
		problem(w, 409, "protocol release artifact already exists")
		return
	}
	if err = writeExclusiveFile(workerPath, worker, 0o700); err != nil {
		_ = os.Remove(packagePath)
		problem(w, 409, "protocol release worker already exists")
		return
	}
	packageDigest := sha256.Sum256(data)
	relativeWorker, _ := filepath.Rel(root, workerPath)
	relativePackage, _ := filepath.Rel(root, packagePath)
	status, publishedAt := "VALIDATED", int64(0)
	if publish {
		status, publishedAt = "PUBLISHED", now
	}
	definition := model.ProtocolDefinition{ID: protocolID, TenantID: tenant, Name: firstNonBlank(manifest.Name, protocolID), Description: manifest.Description, CreatedAt: now, UpdatedAt: now}
	if old, getErr := s.engine.Repo.GetProtocolDefinition(r.Context(), tenant, protocolID); getErr == nil {
		definition.CreatedAt = old.CreatedAt
	}
	artifact := map[string]any{
		"path":          filepath.ToSlash(relativeWorker),
		"packagePath":   filepath.ToSlash(relativePackage),
		"filename":      filename,
		"sha256":        hex.EncodeToString(workerDigest[:]),
		"packageSha256": hex.EncodeToString(packageDigest[:]),
		"size":          len(worker),
		"runtime":       manifest.Runtime,
		"platform":      targetPlatform,
		"uploadedAt":    now,
	}
	if manifest.DeviceCategory != "" {
		artifact["deviceCategory"] = manifest.DeviceCategory
	}
	if len(manifest.Properties) > 0 {
		artifact["properties"] = manifest.Properties
	}
	if len(manifest.FaultCodes) > 0 {
		artifact["faultCodes"] = manifest.FaultCodes
	}
	if buildInfo != nil {
		artifact["build"] = buildInfo
	}
	// Every custom release carries executable regression cases, even when it
	// is uploaded as VALIDATED and published in a later operation.
	testCount, testErr := validateProtocolPackageCasesContextV2(r.Context(), root, artifact, entries, manifest, true)
	if testErr != nil {
		_ = os.Remove(workerPath)
		_ = os.Remove(packagePath)
		problem(w, 422, testErr.Error())
		return
	}
	artifact["testCases"] = testCount
	if buildInfo != nil {
		if targets, ok := buildInfo["targets"].(map[string]string); ok {
			targets[targetPlatform] = "PASSED"
		}
	}
	created, variantErr := storeProtocolVariants(root, directory, artifact, entries, manifest)
	if variantErr != nil {
		_ = os.Remove(workerPath)
		_ = os.Remove(packagePath)
		problem(w, 422, variantErr.Error())
		return
	}
	retained := false
	defer func() {
		if !retained {
			for _, path := range created {
				_ = os.Remove(path)
			}
		}
	}()

	release := model.ProtocolRelease{TenantID: tenant, ProtocolID: protocolID, Version: manifest.Version, Transport: strings.ToUpper(manifest.Transport), PayloadFormat: strings.ToLower(manifest.PayloadFormat), ParserType: parser.GoProtocolParserName, Status: status, Capabilities: manifest.Capabilities, Config: map[string]any{"artifact": artifact, "timeoutMs": 5000}, Artifact: artifact, CreatedAt: now, PublishedAt: publishedAt}
	if err = s.engine.Repo.SaveProtocolDefinition(r.Context(), definition); err == nil {
		err = s.engine.Repo.CreateProtocolRelease(r.Context(), release)
	}
	if err != nil {
		_ = os.Remove(workerPath)
		_ = os.Remove(packagePath)
		s.fail(w, r, err, "")
		return
	}
	retained = true
	var binding any
	bindingWarning := ""
	steps := []map[string]any{{"step": "protocolRelease", "status": "SUCCEEDED", "protocolId": protocolID, "version": release.Version, "published": publish}}
	if productID != "" {
		bound, bindErr := s.bindProtocolRelease(r, protocolID, manifest.Version, productID)
		if bindErr != nil {
			bindingWarning = "协议已发布，设备模板应用失败：" + bindErr.Error() + "。请保留此版本，通过设备模板流程重新应用，无需重复上传。"
			steps = append(steps, map[string]any{"step": "templateBinding", "status": "FAILED", "productId": productID, "detail": bindingWarning})
		} else {
			binding = bound
			steps = append(steps, map[string]any{"step": "templateBinding", "status": "SUCCEEDED", "productId": productID})
		}
	}
	s.audit(r, "protocol.v2.package.upload", "protocolRelease", protocolID+"@"+manifest.Version, map[string]any{"sha256": artifact["packageSha256"], "published": publish, "platform": targetPlatform, "bindingApplied": binding != nil})
	write(w, 201, map[string]any{"definition": definition, "release": release, "manifest": manifest, "binding": binding, "bindingWarning": bindingWarning, "stepResults": steps, "testCases": testCount})
}

type protocolPackageCaseV2 = protocolworker.SampleCase

func validateProtocolPackageCasesContextV2(parent context.Context, root string, artifact map[string]any, entries map[string][]byte, manifest protocolPackageManifestV2, required bool) (int, error) {
	if len(manifest.Samples) > 0 || len(manifest.OperationSamples) > 0 {
		return validateSDKSamples(parent, root, artifact, manifest)
	}
	return protocolworker.ValidateSamples(parent, root, artifact, entries, protocolworker.SampleManifest{ID: manifest.ID, Runtime: manifest.Runtime, Transport: manifest.Transport, PayloadFormat: manifest.PayloadFormat, Capabilities: manifest.Capabilities}, required)
}

func validateSDKSamples(ctx context.Context, root string, artifact map[string]any, manifest protocolPackageManifestV2) (int, error) {
	release := model.ProtocolRelease{
		ProtocolID:    manifest.ID,
		Version:       manifest.Version,
		Transport:     strings.ToUpper(manifest.Transport),
		PayloadFormat: strings.ToLower(manifest.PayloadFormat),
		ParserType:    parser.GoProtocolParserName,
		Capabilities:  manifest.Capabilities,
		Config:        map[string]any{"artifact": artifact, "timeoutMs": 5000},
		Artifact:      artifact,
	}
	count := 0
	var probeRaw *model.RawMessage
	for i, sample := range manifest.Samples {
		payloadBytes, err := json.Marshal(sample.Payload)
		if err != nil {
			return 0, fmt.Errorf("sample[%d] (%s): invalid payload: %w", i, sample.Name, err)
		}
		format := firstNonBlank(sample.PayloadFormat, manifest.PayloadFormat)
		devID := firstNonBlank(sample.DeviceID, "sample-device")
		raw := model.RawMessage{
			MessageID:     fmt.Sprintf("sample_%d", i),
			TenantID:      "sample",
			ProductID:     "sample",
			DeviceID:      devID,
			Protocol:      manifest.ID,
			PayloadFormat: format,
			ReceivedAt:    time.Now().UnixMilli(),
			Payload:       payloadBytes,
		}
		if probeRaw == nil {
			copyRaw := raw
			probeRaw = &copyRaw
		}
		resp, err := protocolworker.Call(ctx, root, release, protocolworker.Request{
			Operation: "decode",
			Raw:       &raw,
			Now:       raw.ReceivedAt,
		})
		if err != nil {
			return 0, fmt.Errorf("sample[%d] (%s) decode failed: %w", i, sample.Name, err)
		}
		if sample.ExpectedType != "" && string(resp.StandardMessage.MessageType) != sample.ExpectedType {
			return 0, fmt.Errorf("sample[%d] (%s): messageType=%q, want %q", i, sample.Name, resp.StandardMessage.MessageType, sample.ExpectedType)
		}
		for k, want := range sample.ExpectedProperties {
			got, exists := resp.StandardMessage.Properties[k]
			if !exists || fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
				return 0, fmt.Errorf("sample[%d] (%s): property %q=%v, want %v", i, sample.Name, k, got, want)
			}
		}
		count++
	}
	for i, op := range manifest.OperationSamples {
		resp, err := protocolworker.Call(ctx, root, release, protocolworker.Request{
			Operation: op.Operation,
			Data:      op.Data,
			Command:   op.Command,
			Now:       time.Now().UnixMilli(),
		})
		if err != nil {
			return 0, fmt.Errorf("operationSample[%d] (%s) %s failed: %w", i, op.Name, op.Operation, err)
		}
		if op.ExpectedDevice != "" && resp.DeviceID != op.ExpectedDevice {
			return 0, fmt.Errorf("operationSample[%d] (%s): deviceId=%q, want %q", i, op.Name, resp.DeviceID, op.ExpectedDevice)
		}
		if op.ExpectedConsume > 0 && resp.Consumed != op.ExpectedConsume {
			return 0, fmt.Errorf("operationSample[%d] (%s): consumed=%d, want %d", i, op.Name, resp.Consumed, op.ExpectedConsume)
		}
		if op.ExpectedReply != "" && !strings.EqualFold(resp.Reply, op.ExpectedReply) {
			return 0, fmt.Errorf("operationSample[%d] (%s): reply=%q, want %q", i, op.Name, resp.Reply, op.ExpectedReply)
		}
		count++
	}
	if count == 0 {
		return 0, errors.New("protocol package must declare at least one passing sample")
	}
	if probeRaw != nil {
		runner := parser.ExternalParser{Root: root}
		if runner.ProbeServe(ctx, release.Config, parser.DecodeRequest(*probeRaw)) == nil {
			artifact["workerMode"] = parser.WorkerModeServe
		}
	}
	return count, nil
}

func inspectProtocolPackageV2(reader *zip.Reader) (map[string][]byte, error) {
	if len(reader.File) == 0 || len(reader.File) > 100 {
		return nil, errors.New("protocol package must contain between 1 and 100 entries")
	}
	entries := make(map[string][]byte, len(reader.File))
	var expanded int64
	for _, entry := range reader.File {
		name := filepath.ToSlash(strings.TrimSpace(entry.Name))
		clean := filepath.ToSlash(filepath.Clean(name))
		if name == "" || strings.HasPrefix(clean, "../") || clean == ".." || filepath.IsAbs(name) || entry.FileInfo().Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("unsafe ZIP entry %q", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		if _, exists := entries[clean]; exists {
			return nil, fmt.Errorf("duplicate ZIP entry %q", clean)
		}
		if entry.UncompressedSize64 > uint64(maxProtocolPackageV2) {
			return nil, fmt.Errorf("ZIP entry %q is too large", name)
		}
		expanded += int64(entry.UncompressedSize64)
		if expanded > maxProtocolPackageExpandedV2 {
			return nil, errors.New("expanded protocol package exceeds 128 MiB")
		}
		stream, err := entry.Open()
		if err != nil {
			return nil, err
		}
		content, readErr := io.ReadAll(io.LimitReader(stream, maxProtocolPackageV2+1))
		closeErr := stream.Close()
		if readErr != nil || closeErr != nil || int64(len(content)) > maxProtocolPackageV2 {
			return nil, fmt.Errorf("read ZIP entry %q", name)
		}
		entries[clean] = content
	}
	return entries, nil
}

func validateProtocolManifestV2(protocolID string, manifest protocolPackageManifestV2) error {
	if manifest.SchemaVersion != 1 {
		return errors.New("manifest schemaVersion must be 1")
	}
	if manifest.ID != protocolID || !protocolSegmentV2.MatchString(manifest.ID) {
		return errors.New("manifest id must match the protocol id in the URL")
	}
	if !protocolSegmentV2.MatchString(manifest.Version) {
		return errors.New("manifest version is required")
	}
	if manifest.Runtime != protocolworker.Runtime {
		return errors.New("manifest runtime must be go-protocol-v2")
	}
	seen := map[string]bool{}
	for _, capability := range manifest.Capabilities {
		if seen[capability] || (capability != "decode" && capability != "ingress" && capability != "encode") {
			return fmt.Errorf("unsupported or repeated protocol capability %q", capability)
		}
		seen[capability] = true
	}
	if !seen["decode"] {
		return errors.New("go-protocol-v2 requires decode capability")
	}
	if len(manifest.Entrypoints) == 0 {
		return errors.New("manifest entrypoints are required")
	}
	if strings.TrimSpace(manifest.Transport) == "" || strings.TrimSpace(manifest.PayloadFormat) == "" {
		return errors.New("manifest transport and payloadFormat are required")
	}
	for platform, entrypoint := range manifest.Entrypoints {
		if !protocolSegmentV2.MatchString(platform) {
			return fmt.Errorf("invalid entrypoint platform %q", platform)
		}
		clean := filepath.ToSlash(filepath.Clean(entrypoint))
		if entrypoint == "" || clean == ".." || strings.HasPrefix(clean, "../") || filepath.IsAbs(entrypoint) {
			return fmt.Errorf("unsafe entrypoint for %s", platform)
		}
	}
	return nil
}

func writeExclusiveFile(path string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(path)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return closeErr
	}
	return nil
}
