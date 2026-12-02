package pkg

import (
	"archive/zip"
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// BuildFatJar merges application classes and dependencies, preserving the first
// occurrence of ordinary entries and combining all service provider files.
func BuildFatJar(jarPath, classesDir, manifest string, deps []string) error {
	base, err := os.CreateTemp("", "asu-base-*.jar")
	if err != nil {
		return err
	}
	defer os.Remove(base.Name())
	if err := base.Close(); err != nil {
		return err
	}
	if out, stderr, err := Run(exec.Command("jar", "cfm", base.Name(), manifest, "-C", classesDir, ".")); err != nil {
		return fmt.Errorf("create application JAR: %w\n%s\n%s", err, out, stderr)
	}
	return writeJar(jarPath, func(zw *zip.Writer) error {
		services := make(map[string][]string)
		seen := make(map[string]bool)
		// This entry is generated below, even if an input archive contains it.
		seen["META-INF/dependencies-static.lib"] = true
		for i, path := range append([]string{base.Name()}, deps...) {
			if err := addJar(path, zw, services, seen, i != 0); err != nil {
				return err
			}
		}
		var names []string
		for name := range services {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			providers := make(map[string]bool)
			var content strings.Builder
			for _, line := range services[name] {
				if !providers[line] {
					providers[line] = true
					fmt.Fprintln(&content, line)
				}
			}
			if err := writeJarEntry(zw, name, []byte(content.String())); err != nil {
				return err
			}
		}
		var content bytes.Buffer
		for _, dep := range deps {
			fmt.Fprintln(&content, "lib/"+filepath.Base(dep))
		}
		return writeJarEntry(zw, "META-INF/dependencies-static.lib", content.Bytes())
	})
}

// writeJar publishes the archive only after every entry and the central
// directory have been successfully written and closed.
func writeJar(path string, write func(*zip.Writer) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".asu-jar-*.tmp")
	if err != nil {
		return fmt.Errorf("create output JAR: %w", err)
	}
	defer os.Remove(file.Name())
	zw := zip.NewWriter(file)
	writeErr := write(zw)
	zipErr := zw.Close()
	closeErr := file.Close()
	for _, err := range []error{writeErr, zipErr, closeErr} {
		if err != nil {
			return fmt.Errorf("write JAR %s: %w", path, err)
		}
	}
	return os.Rename(file.Name(), path)
}

func writeJarEntry(zw *zip.Writer, name string, content []byte) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}

func addJar(path string, zw *zip.Writer, services map[string][]string, seen map[string]bool, dependency bool) error {
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("open JAR %s: %w", path, err)
	}
	defer r.Close()
	for _, f := range r.File {
		name := f.Name
		upper := strings.ToUpper(name)
		if f.FileInfo().IsDir() {
			continue
		}
		if dependency && (upper == "META-INF/MANIFEST.MF" || upper == "META-INF/INDEX.LIST" || isJarSignature(upper)) {
			continue
		}
		service := services != nil && strings.HasPrefix(name, "META-INF/services/")
		if !service && seen[name] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("open %s in %s: %w", name, path, err)
		}
		if service {
			scanner := bufio.NewScanner(rc)
			for scanner.Scan() {
				line, _, _ := strings.Cut(scanner.Text(), "#")
				if line = strings.TrimSpace(line); line != "" {
					services[name] = append(services[name], line)
				}
			}
			err = scanner.Err()
		} else {
			var w io.Writer
			w, err = zw.CreateHeader(&f.FileHeader)
			if err == nil {
				_, err = io.Copy(w, rc)
			}
			seen[name] = true
		}
		closeErr := rc.Close()
		if err != nil {
			return fmt.Errorf("copy %s from %s: %w", name, path, err)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func isJarSignature(upper string) bool {
	if !strings.HasPrefix(upper, "META-INF/") {
		return false
	}
	name := strings.TrimPrefix(upper, "META-INF/")
	if strings.Contains(name, "/") {
		return false
	}
	return strings.HasPrefix(name, "SIG-") || strings.HasSuffix(name, ".SF") || strings.HasSuffix(name, ".RSA") || strings.HasSuffix(name, ".DSA") || strings.HasSuffix(name, ".EC")
}

func AddJarKeepManifest(path string, zw *zip.Writer, services map[string][]string) error {
	return addJar(path, zw, services, make(map[string]bool), false)
}

func AddJarSkipManifest(path string, zw *zip.Writer, services map[string][]string) error {
	return addJar(path, zw, services, make(map[string]bool), true)
}

// AddFileToJar replaces an existing entry without risking the original archive
// if reading or writing fails.
func AddFileToJar(jarPath, name string, content []byte) error {
	return writeJar(jarPath, func(zw *zip.Writer) error {
		if err := addJar(jarPath, zw, nil, map[string]bool{name: true}, false); err != nil {
			return err
		}
		return writeJarEntry(zw, name, content)
	})
}

// CopyExplib copies dependencies beside a JAR without deleting source libraries.
func CopyExplib(outDir string, deps []string) error {
	libDir := filepath.Join(outDir, "lib")
	if err := os.MkdirAll(libDir, 0755); err != nil {
		return fmt.Errorf("create dependency directory: %w", err)
	}
	seen := make(map[string]string)
	for _, dep := range deps {
		name := strings.ToLower(filepath.Base(dep))
		if previous, ok := seen[name]; ok && !SamePath(previous, dep) {
			return fmt.Errorf("dependencies have conflicting filenames: %s and %s", previous, dep)
		}
		seen[name] = dep
	}
	for _, dep := range deps {
		target := filepath.Join(libDir, filepath.Base(dep))
		data, err := os.ReadFile(dep)
		if err != nil {
			return fmt.Errorf("read dependency %s: %w", dep, err)
		}
		if SamePath(dep, target) {
			continue
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return fmt.Errorf("write dependency %s: %w", target, err)
		}
	}
	Ok("Exported %d dependencies to %s", len(deps), libDir)
	return nil
}
