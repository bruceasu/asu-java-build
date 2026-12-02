package pkg

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func requireJDK(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"javac", "jar", "java"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("JDK integration test requires %s: %v", tool, err)
		}
	}
}

func testArchive(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	if err := writeJar(path, func(zw *zip.Writer) error {
		for name, content := range entries {
			if err := writeJarEntry(zw, name, []byte(content)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func readArchive(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	entries := make(map[string]string)
	for _, f := range r.File {
		if _, exists := entries[f.Name]; exists {
			t.Fatalf("duplicate archive entry %s", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[f.Name] = string(data)
	}
	return entries
}

func TestManifestLongClasspath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "MANIFEST.MF")
	longName := strings.Repeat("a", 100) + ".jar"
	main := strings.Repeat("packageName.", 10) + "Main"
	if err := WriteManifest(path, main, []string{"first.jar", longName, "space #%.jar"}, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\r\n") {
		if len(line) > 72 {
			t.Fatalf("manifest physical line exceeds 72 bytes: %q", line)
		}
	}
	unfolded := strings.ReplaceAll(string(data), "\r\n ", "")
	want := "Class-Path: lib/first.jar lib/" + longName + " lib/space%20%23%25.jar\r\n"
	if !strings.Contains(unfolded, want) || !strings.Contains(unfolded, "Main-Class: "+main+"\r\n") {
		t.Fatalf("incorrect unfolded manifest: %s", unfolded)
	}
}

func TestStandaloneJarWithSpacedPathsAndDependencies(t *testing.T) {
	requireJDK(t)
	t.Chdir(t.TempDir())
	writeTestFile(t, "dependency source/Helper.java", `package helper; public class Helper { public static String message() { return "dependency loaded"; } }`)
	if err := os.MkdirAll("dependency classes", 0755); err != nil {
		t.Fatal(err)
	}
	if err := JavacCompile([]string{"dependency source/Helper.java"}, "dependency classes", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("lib", 0755); err != nil {
		t.Fatal(err)
	}
	dep := filepath.Join("lib", strings.Repeat("long", 20)+" # dependency.jar")
	if err := BuildJar(dep, "dependency classes", "helper.Helper", false, nil); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, "source folder/nested/Main.java", `public class Main { public static void main(String[] args) { System.out.println(helper.Helper.message()); } }`)
	jar, main, err := BuildJavaProject("source folder", "output folder", "app.jar", "", false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if main != "Main" {
		t.Fatalf("default package main inferred as %q", main)
	}
	out, stderr, err := Run(exec.Command("java", "-jar", jar))
	if err != nil || strings.TrimSpace(out) != "dependency loaded" {
		t.Fatalf("java -jar: %v\n%s\n%s", err, out, stderr)
	}
}

func TestFatJarMergesServicesAndPreservesApplicationEntries(t *testing.T) {
	requireJDK(t)
	root := t.TempDir()
	classes := filepath.Join(root, "classes")
	writeTestFile(t, filepath.Join(classes, "shared.txt"), "application")
	service := "META-INF/services/example.Service"
	writeTestFile(t, filepath.Join(classes, service), "example.App\n")
	manifest := filepath.Join(root, "manifest.mf")
	if err := WriteManifest(manifest, "Main", nil, true); err != nil {
		t.Fatal(err)
	}
	dep := filepath.Join(root, "dependency.jar")
	testArchive(t, dep, map[string]string{
		service:      "example.Dependency # comment\nexample.App\nexample.Dependency\n",
		"shared.txt": "dependency", "META-INF/MANIFEST.MF": "wrong manifest",
		"META-INF/SIGNATURE.SF": "invalid signature", "META-INF/KEY.RSA": "invalid signature",
	})
	jar := filepath.Join(root, "app.jar")
	if err := BuildFatJar(jar, classes, manifest, []string{dep, dep}); err != nil {
		t.Fatal(err)
	}
	entries := readArchive(t, jar)
	if entries[service] != "example.App\nexample.Dependency\n" || entries["shared.txt"] != "application" {
		t.Fatalf("incorrect merge: %#v", entries)
	}
	if _, exists := entries["META-INF/SIGNATURE.SF"]; exists {
		t.Fatal("dependency signature retained")
	}
	if _, exists := entries["META-INF/KEY.RSA"]; exists {
		t.Fatal("dependency signature retained")
	}
	before, err := os.ReadFile(jar)
	if err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(root, "broken.jar")
	writeTestFile(t, broken, "not a ZIP")
	if err := BuildFatJar(jar, classes, manifest, []string{broken}); err == nil {
		t.Fatal("corrupt dependency was accepted")
	}
	after, err := os.ReadFile(jar)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("failed packaging replaced the previous JAR")
	}
	if err := BuildFatJar(jar, filepath.Join(root, "missing"), manifest, nil); err == nil {
		t.Fatal("missing classes were accepted")
	}
}

func TestAddFileToJarReplacesEntryAndReportsErrors(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "app.jar")
	testArchive(t, jar, map[string]string{"a": "old", "b": "keep"})
	if err := AddFileToJar(jar, "a", []byte("new")); err != nil {
		t.Fatal(err)
	}
	entries := readArchive(t, jar)
	if entries["a"] != "new" || entries["b"] != "keep" {
		t.Fatalf("incorrect archive update: %#v", entries)
	}
	writeTestFile(t, jar, "corrupt")
	if err := AddFileToJar(jar, "a", nil); err == nil {
		t.Fatal("corrupt JAR accepted")
	}
	data, _ := os.ReadFile(jar)
	if string(data) != "corrupt" {
		t.Fatal("failed update modified input")
	}
}

func TestCopyExplibErrors(t *testing.T) {
	root := t.TempDir()
	if err := CopyExplib(root, []string{filepath.Join(root, "missing.jar")}); err == nil {
		t.Fatal("missing dependency accepted")
	}
	first, second := filepath.Join(root, "a", "same.jar"), filepath.Join(root, "b", "same.jar")
	writeTestFile(t, first, "first")
	writeTestFile(t, second, "second")
	if err := CopyExplib(root, []string{first, second}); err == nil {
		t.Fatal("conflicting dependency filenames accepted")
	}
}

func TestMavenJarOutputInTargetPreservesDependencies(t *testing.T) {
	requireJDK(t)
	t.Chdir(t.TempDir())
	writeTestFile(t, "target/classes/resource.txt", "application")
	testArchive(t, "dependency.jar", map[string]string{"resource": "dependency"})
	if err := CopyExplib("target", []string{"dependency.jar"}); err != nil {
		t.Fatal(err)
	}
	if err := BuildMavenJar("target/app.jar", "Main", false); err != nil {
		t.Fatal(err)
	}
	if entries := readArchive(t, "target/lib/dependency.jar"); entries["resource"] != "dependency" {
		t.Fatal("source dependency damaged")
	}
}

func TestMainClassMavenProperties(t *testing.T) {
	for _, tc := range []struct{ name, properties, want string }{
		{"nested", "<start-class>${entry}</start-class><entry>${package}.Main</entry><package>com.example</package>", "com.example.Main"},
		{"missing", "<start-class>${missing}</start-class>", ""},
		{"cycle", "<start-class>${entry}</start-class><entry>${start-class}</entry>", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			writeTestFile(t, "pom.xml", "<project><properties>"+tc.properties+"</properties></project>")
			got, err := ExtractMainClassFromPom()
			if tc.want == "" {
				if err == nil {
					t.Fatal("unresolved property accepted")
				}
			} else if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestStageRuntimeInputExcludesGeneratedOutput(t *testing.T) {
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	writeTestFile(t, jar, "app")
	writeTestFile(t, filepath.Join(root, "lib", "dep.jar"), "dependency")
	writeTestFile(t, filepath.Join(root, "runtime", "runtime-file"), "runtime")
	writeTestFile(t, filepath.Join(root, "dist", "app", "output"), "output")
	stage, cleanup, err := stageRuntimeInput(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, name := range []string{"app.jar", "lib/dep.jar"} {
		if _, err := os.Stat(filepath.Join(stage, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"runtime", "dist"} {
		if _, err := os.Stat(filepath.Join(stage, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected staged output: %s", name)
		}
	}
}

func TestRuntimeDoesNotDeleteExistingDirectory(t *testing.T) {
	root := t.TempDir()
	jar := filepath.Join(root, "app.jar")
	testArchive(t, jar, map[string]string{"app": "application"})
	marker := filepath.Join(root, "runtime", "keep.txt")
	writeTestFile(t, marker, "user data")
	err := BuildRuntimeAppImage(jar, root, "App", "Main", "", "", "", "", false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected existing-directory error, got %v", err)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "user data" {
		t.Fatalf("existing runtime directory was changed: %q, %v", data, err)
	}
}
