// Command proto-pack compiles a Go protocol package built with pkg/protocolsdk,
// extracts its self-describing manifest.json, and packages binaries + manifest
// into a ready-to-upload .zip archive.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"iot-platform/pkg/protocolsdk"
)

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
	descOut, err := exec.Command(hostBin, "describe").CombinedOutput()
	if err != nil {
		return fmt.Errorf("describe failed: %w\n%s", err, string(descOut))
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
	targets := parsePlatforms(platformsRaw)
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

	// 3. Write manifest.json + binaries to zip.
	if outPath == "" {
		outPath = fmt.Sprintf("%s-%s.zip", manifest.ID, manifest.Version)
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

func parsePlatforms(raw string) []platform {
	var out []platform
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.Split(item, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		out = append(out, platform{goos: parts[0], goarch: parts[1]})
	}
	return out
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
