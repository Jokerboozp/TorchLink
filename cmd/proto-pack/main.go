// Command proto-pack compiles a Go protocol package built with pkg/protocolsdk,
// extracts its self-describing manifest.json, and packages binaries + manifest
// into a ready-to-upload .zip archive.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"time"

	"iot-platform/pkg/protocolsdk"
)

var validPlatformSegment = regexp.MustCompile(`^[a-z0-9]+$`)
var validFilenameSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func main() {
	dir := flag.String("dir", ".", "protocol package directory containing main.go")
	out := flag.String("out", "", "output zip path (default <id>-<version>.zip in current directory)")
	platforms := flag.String("platforms", runtime.GOOS+"/"+runtime.GOARCH, "comma-separated target os/arch list, e.g. linux/amd64,linux/arm64")
	skipTest := flag.Bool("skip-test", false, "skip running go test before building")
	flag.Parse()

	if err := run(*dir, *out, *platforms, *skipTest); err != nil {
		fmt.Fprintf(os.Stderr, "proto-pack: %v\n", err)
		os.Exit(1)
	}
}

func run(dir, outPath, platformsRaw string, skipTest bool) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if !skipTest {
		cmd := exec.Command("go", "test", "./...")
		cmd.Dir = absDir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("go test failed: %w", err)
		}
	}

	tmpDir, err := os.MkdirTemp("", "proto-pack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	// 1. Build a host binary to invoke `describe` and obtain manifest metadata.
	hostBin := filepath.Join(tmpDir, "host-proto")
	if runtime.GOOS == "windows" {
		hostBin += ".exe"
	}
	if err := buildBinary(absDir, runtime.GOOS, runtime.GOARCH, hostBin); err != nil {
		return fmt.Errorf("build host binary for describe: %w", err)
	}
	descOut, err := exec.Command(hostBin, "describe").Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
			return fmt.Errorf("describe failed: %w\n%s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return fmt.Errorf("describe failed: %w", err)
	}
	var manifest protocolsdk.Manifest
	if err := json.Unmarshal(descOut, &manifest); err != nil {
		return fmt.Errorf("parse describe output: %w", err)
	}
	if strings.TrimSpace(manifest.ID) == "" || strings.TrimSpace(manifest.Version) == "" {
		return fmt.Errorf("protocol Meta() must declare non-empty ID and Version")
	}
	if len(manifest.Samples) == 0 {
		return fmt.Errorf("protocol Samples() must include at least one verification sample")
	}

	// 2. Cross-compile each target platform.
	targets, err := parsePlatforms(platformsRaw)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return fmt.Errorf("no valid target platforms specified")
	}
	manifest.Entrypoints = map[string]string{}
	manifest.Checksums = map[string]string{}

	type builtFile struct {
		zipPath  string
		diskPath string
	}
	var files []builtFile
	for _, target := range targets {
		binName := "protocol"
		if target.goos == "windows" {
			binName = "protocol.exe"
		}
		rel := fmt.Sprintf("bin/%s_%s/%s", target.goos, target.goarch, binName)
		diskPath := filepath.Join(tmpDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(diskPath), 0o755); err != nil {
			return err
		}
		if err := buildBinary(absDir, target.goos, target.goarch, diskPath); err != nil {
			return fmt.Errorf("build %s/%s: %w", target.goos, target.goarch, err)
		}
		sum, err := sha256File(diskPath)
		if err != nil {
			return err
		}
		key := target.goos + "/" + target.goarch
		manifest.Entrypoints[key] = rel
		manifest.Checksums[key] = sum
		files = append(files, builtFile{zipPath: rel, diskPath: diskPath})
	}

	// 2.5. Verify built-in decode samples against the compiled host binary.
	hostKey := runtime.GOOS + "/" + runtime.GOARCH
	verifyBin := ""
	for _, f := range files {
		if manifest.Entrypoints[hostKey] == f.zipPath {
			verifyBin = f.diskPath
			break
		}
	}
	if verifyBin == "" && !skipTest {
		verifyBin = hostBin
	}
	if verifyBin != "" && !skipTest {
		if err := verifySamples(verifyBin, manifest); err != nil {
			return err
		}
	}

	// 3. Write manifest.json + binaries to zip.
	if outPath == "" {
		safeID := sanitizeFilenameSegment(manifest.ID)
		safeVersion := sanitizeFilenameSegment(manifest.Version)
		if !validFilenameSegment.MatchString(safeID) || !validFilenameSegment.MatchString(safeVersion) {
			return fmt.Errorf("invalid protocol id %q or version %q for output filename", manifest.ID, manifest.Version)
		}
		outPath = fmt.Sprintf("%s-%s.zip", safeID, safeVersion)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil && filepath.Dir(outPath) != "." {
		return err
	}
	zf, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer zf.Close()

	zw := zip.NewWriter(zf)
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	mw, err := zw.Create("manifest.json")
	if err != nil {
		return err
	}
	if _, err := mw.Write(manifestBytes); err != nil {
		return err
	}
	for _, f := range files {
		hdr := &zip.FileHeader{
			Name:   f.zipPath,
			Method: zip.Deflate,
		}
		hdr.SetMode(0o755)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		in, err := os.Open(f.diskPath)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(w, in)
		in.Close()
		if copyErr != nil {
			return copyErr
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	fmt.Printf("packed %s (%s@%s, targets=%d, samples=%d)\n", outPath, manifest.ID, manifest.Version, len(targets), len(manifest.Samples))
	return nil
}

type platform struct{ goos, goarch string }

func parsePlatforms(raw string) ([]platform, error) {
	var out []platform
	seen := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.Split(item, "/")
		if len(parts) != 2 || !validPlatformSegment.MatchString(parts[0]) || !validPlatformSegment.MatchString(parts[1]) {
			return nil, fmt.Errorf("invalid platform %q (expected os/arch, e.g. linux/amd64)", item)
		}
		key := parts[0] + "/" + parts[1]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, platform{goos: parts[0], goarch: parts[1]})
	}
	return out, nil
}

func sanitizeFilenameSegment(s string) string {
	s = strings.TrimSpace(s)
	s = filepath.Base(strings.ReplaceAll(s, "\\", "/"))
	return s
}

func buildBinary(dir, goos, goarch, outPath string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", outPath, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func verifySamples(binPath string, manifest protocolsdk.Manifest) error {
	for i, sample := range manifest.Samples {
		label := strings.TrimSpace(sample.Name)
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		payloadBytes, err := json.Marshal(sample.Payload)
		if err != nil {
			return fmt.Errorf("sample %q: marshal payload: %w", label, err)
		}
		format := strings.TrimSpace(sample.PayloadFormat)
		if format == "" {
			format = strings.TrimSpace(manifest.PayloadFormat)
		}
		if format == "" {
			format = "json"
		}
		deviceID := strings.TrimSpace(sample.DeviceID)
		if deviceID == "" {
			deviceID = "pack-verify-device"
		}
		reqBytes, err := json.Marshal(map[string]any{
			"version":   2,
			"operation": "decode",
			"raw": map[string]any{
				"messageId":     fmt.Sprintf("raw_sample_%d", i+1),
				"tenantId":      "pack-verify",
				"productId":     "pack-verify",
				"deviceId":      deviceID,
				"protocol":      manifest.ID,
				"payloadFormat": format,
				"receivedAt":    int64(1700000000000),
				"payload":       json.RawMessage(payloadBytes),
			},
			"now": int64(1700000000000),
		})
		if err != nil {
			return fmt.Errorf("sample %q: marshal decode request: %w", label, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, binPath)
		cmd.Stdin = bytes.NewReader(append(reqBytes, '\n'))
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		cancel()

		var resp struct {
			Error           string `json:"error"`
			StandardMessage *struct {
				MessageType string         `json:"messageType"`
				Properties  map[string]any `json:"properties"`
			} `json:"standardMessage"`
		}
		if parseErr := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &resp); parseErr != nil {
			if runErr != nil {
				detail := strings.TrimSpace(stderr.String())
				if detail == "" {
					detail = strings.TrimSpace(stdout.String())
				}
				return fmt.Errorf("sample %q: decode failed: %w (%s)", label, runErr, detail)
			}
			return fmt.Errorf("sample %q: invalid decode output: %w", label, parseErr)
		}
		if resp.Error != "" {
			return fmt.Errorf("sample %q: decode returned error: %s", label, resp.Error)
		}
		if runErr != nil {
			return fmt.Errorf("sample %q: decode process failed: %w", label, runErr)
		}
		if resp.StandardMessage == nil {
			return fmt.Errorf("sample %q: decode returned empty standardMessage", label)
		}
		if sample.ExpectedType != "" && resp.StandardMessage.MessageType != sample.ExpectedType {
			return fmt.Errorf("sample %q: messageType got %q, want %q", label, resp.StandardMessage.MessageType, sample.ExpectedType)
		}
		for k, want := range sample.ExpectedProperties {
			got, ok := resp.StandardMessage.Properties[k]
			if !ok {
				return fmt.Errorf("sample %q: missing expected property %q (want %v)", label, k, want)
			}
			if !reflect.DeepEqual(got, want) {
				return fmt.Errorf("sample %q: property %q got %v (%T), want %v (%T)", label, k, got, got, want, want)
			}
		}
	}
	return nil
}
