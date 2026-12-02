package pkg

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// CollectJavaFiles 收集指定目录下的所有 Java 文件
func CollectJavaFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".java") {
			ap, err := filepath.Abs(p)
			if err != nil {
				return err
			}
			files = append(files, ap)
		}
		return nil
	})
	return files, err
}

var pkgRe = regexp.MustCompile(`(?m)^\s*package\s+([a-zA-Z0-9_\.]+)\s*;`)

// InferMainFromSingle 从单个 Java 文件推断主类名
func InferMainFromSingle(srcRoot, onlyFile string) (string, error) {
	b, err := os.ReadFile(onlyFile)
	if err != nil {
		return "", err
	}
	className := strings.TrimSuffix(filepath.Base(onlyFile), filepath.Ext(onlyFile))
	if m := pkgRe.FindSubmatch(b); len(m) == 2 {
		return string(m[1]) + "." + className, nil
	}
	return className, nil
}

func findJavaSourceForClass(javaFiles []string, className string) string {
	className = strings.TrimSpace(className)
	if className == "" {
		return ""
	}
	if i := strings.IndexByte(className, '$'); i >= 0 {
		className = className[:i]
	}
	for _, source := range javaFiles {
		baseName := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
		qualifiedName := baseName
		if data, err := os.ReadFile(source); err == nil {
			if match := pkgRe.FindSubmatch(data); len(match) == 2 {
				qualifiedName = string(match[1]) + "." + baseName
			}
		}
		if qualifiedName == className {
			return source
		}
	}
	return ""
}

// JavacCompile 编译 Java 源文件
func JavacCompile(javaFiles []string, out string, deps []string) error {
	argsFile, err := os.CreateTemp("", "javac-sources-*.txt")
	if err != nil {
		return fmt.Errorf("create temp args file: %w", err)
	}
	defer os.Remove(argsFile.Name())

	for _, f := range javaFiles {
		// javac argument files tokenize whitespace and interpret backslash escapes.
		quoted := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(f)
		if _, err := fmt.Fprintf(argsFile, "\"%s\"\n", quoted); err != nil {
			argsFile.Close()
			return fmt.Errorf("write javac arguments: %w", err)
		}
	}
	if err := argsFile.Close(); err != nil {
		return err
	}

	cp := []string{out}
	cp = append(cp, deps...)

	// 打印 javac 命令
	fmt.Println("[INFO] javac command:")
	fmt.Print("javac  -parameters -encoding utf-8 -d ", out, " -cp ", strings.Join(cp, string(os.PathListSeparator)), " @"+argsFile.Name())
	fmt.Println()

	cmd := exec.Command("javac", "-parameters", "-encoding", "utf-8", "-d", out, "-cp", strings.Join(cp, string(os.PathListSeparator)), "@"+argsFile.Name())
	outb, errb, err := Run(cmd)
	if err != nil {
		return fmt.Errorf("javac failed: %v\n%s\n%s", err, outb, errb)
	}
	return nil
}

// BuildJavaProject 处理普通 Java 项目的完整构建流程
func BuildJavaProject(
	srcDir, outDir, jarName, mainFQCN string,
	skipJar, staticMode, expLib bool,
) (jarPath, mainClass string, err error) {
	// 收集源码
	javaFiles, err := CollectJavaFiles(srcDir)
	if err != nil {
		return "", "", err
	}
	if len(javaFiles) == 0 {
		return "", "", fmt.Errorf("no .java files under %q", srcDir)
	}
	// 推断/获取主类
	mainClass = strings.TrimSpace(mainFQCN)
	if mainClass == "" {
		if len(javaFiles) == 1 {
			mc, err := InferMainFromSingle(srcDir, javaFiles[0])
			if err != nil {
				return "", "", fmt.Errorf("failed to infer main class: %w", err)
			}
			mainClass = mc
			Info("[MAIN] Single source; inferred main: %s", mainClass)
		} else {
			Info("[HINT] Multiple source files detected. Set -main com.example.Main if you want a runnable JAR.")
		}
	}
	dependencySources := javaFiles
	if mainSource := findJavaSourceForClass(javaFiles, mainClass); mainSource != "" {
		dependencySources = []string{mainSource}
	}
	deps, cleanupDeps, err := CollectDeps(dependencySources)
	if err != nil {
		return "", "", err
	}
	if cleanupDeps != nil {
		defer cleanupDeps()
	}

	// 创建输出目录
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create out dir: %w", err)
	}

	classesDir := filepath.Join(filepath.Dir(srcDir), "classes")
	if err := os.MkdirAll(classesDir, 0755); err != nil {
		return "", "", fmt.Errorf("create classes directory: %w", err)
	}

	// 编译
	if err := JavacCompile(javaFiles, classesDir, deps); err != nil {
		return "", "", err
	}
	Ok("Compiled %d source file(s) to %s", len(javaFiles), classesDir)

	// 打 JAR（可选）
	if !skipJar && mainClass != "" {
		jarPath = filepath.Join(outDir, jarName)
		if err := BuildJar(jarPath, classesDir, mainClass, staticMode, deps); err != nil {
			return "", "", err
		}
		Ok("Built runnable JAR: %s", jarPath)
		Info(`[RUN] java -jar "%s"`, jarPath)
	} else {
		mainClassHint := mainClass
		if mainClassHint == "" {
			mainClassHint = "YourMainClass"
		}
		Info(`[RUN] java -cp "%s" %s`, classesDir, mainClassHint)
	}

	// 导出依赖
	if expLib || (jarPath != "" && !staticMode && len(deps) > 0) {
		dependencyOut := outDir
		if jarPath != "" {
			dependencyOut = filepath.Dir(jarPath)
		}
		if err := CopyExplib(dependencyOut, deps); err != nil {
			return "", "", err
		}
	}

	return jarPath, mainClass, nil
}

// CollectDeps 收集依赖：lib/**/*.jar + dep.lib
func CollectDeps(javaFiles []string) ([]string, func(), error) {
	var deps []string
	var mavenSpecs []MavenDependency

	// 1. lib/**/*.jar
	filepath.WalkDir("lib", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jar") {
			abs, _ := filepath.Abs(p)
			deps = append(deps, abs)
		}
		return nil
	})

	// 2. dep.lib
	depFile := "dep.lib"
	if b, err := os.ReadFile(depFile); err == nil {
		scanner := bufio.NewScanner(bytes.NewReader(b))
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			if spec, ok := ParseMavenDependency(line); ok {
				mavenSpecs = append(mavenSpecs, spec)
				continue
			}

			// 绝对路径
			if filepath.IsAbs(line) {
				if _, err := os.Stat(line); err == nil {
					deps = append(deps, line)
				} else {
					fmt.Printf("[WARN] dependency not found: %s\n", line)
				}
				continue
			}

			// 相对路径
			if _, err := os.Stat(line); err == nil {
				abs, _ := filepath.Abs(line)
				deps = append(deps, abs)
			} else {
				home, _ := os.UserHomeDir()
				alt := filepath.Join(home, ".m2", "repository", line)
				if _, err := os.Stat(alt); err == nil {
					deps = append(deps, alt)
				} else {
					fmt.Printf("[WARN] dependency not found: %s\n", line)
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return nil, nil, fmt.Errorf("read dep.lib: %w", err)
		}
	}

	for _, source := range javaFiles {
		declarations, err := ReadJavaDependencyDirectives(source)
		if err != nil {
			return nil, nil, err
		}
		mavenSpecs = append(mavenSpecs, declarations.Maven...)
		deps = append(deps, declarations.Jars...)
	}

	resolved, cleanup, err := ResolveMavenDependencies(mavenSpecs)
	if err != nil {
		return nil, nil, err
	}
	deps = append(deps, resolved...)

	fmt.Println("[INFO] Collected dependencies:")
	for _, d := range deps {
		fmt.Println("   ", d)
	}
	return deps, cleanup, nil
}

// BuildJar 构建 JAR 文件
func BuildJar(jarPath, classesDir, mainClass string, staticMode bool, deps []string) error {
	manifest, err := os.CreateTemp("", "MANIFEST-*.mf")
	if err != nil {
		return fmt.Errorf("create manifest: %w", err)
	}
	defer os.Remove(manifest.Name())
	if err := manifest.Close(); err != nil {
		return err
	}

	if err := WriteManifest(manifest.Name(), mainClass, deps, staticMode); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	if staticMode {
		return BuildFatJar(jarPath, classesDir, manifest.Name(), deps)
	}

	// 普通 JAR
	cmd := exec.Command("jar", "cfm", jarPath, manifest.Name(), "-C", classesDir, ".")
	outb, errb, err := Run(cmd)
	if err != nil {
		hint := ""
		if runtime.GOOS == "windows" {
			hint = "\n(Hint: ensure a JDK is in PATH so 'jar' is available)"
		}
		return fmt.Errorf("jar failed: %v%s\n%s\n%s", err, hint, outb, errb)
	}
	// 写 META-INF/dependencies.lib
	if len(deps) > 0 {
		var content bytes.Buffer
		for _, d := range deps {
			fmt.Fprintln(&content, "lib/"+filepath.Base(d))
		}
		return AddFileToJar(jarPath, "META-INF/dependencies.lib", content.Bytes())
	}
	return nil
}

// WriteManifest 写入 MANIFEST.MF 文件
func WriteManifest(path, mainClass string, deps []string, staticMode bool) error {
	var buf bytes.Buffer
	writeManifestHeader(&buf, "Manifest-Version", "1.0")
	writeManifestHeader(&buf, "Main-Class", mainClass)
	if !staticMode && len(deps) > 0 {
		var paths []string
		for _, d := range deps {
			paths = append(paths, "lib/"+url.PathEscape(filepath.Base(d)))
		}
		writeManifestHeader(&buf, "Class-Path", strings.Join(paths, " "))
	}

	buf.WriteString("\r\n") // manifest 结束必须有空行
	//fmt.Printf("[INFO] Generated MANIFEST.MF(%s):\n%s\n", path, buf.String())
	return os.WriteFile(path, buf.Bytes(), 0644)
}

func writeManifestHeader(buf *bytes.Buffer, key, value string) {
	line := key + ": " + value
	for len(line) > 72 {
		buf.WriteString(line[:72] + "\r\n")
		line = " " + line[72:]
	}
	buf.WriteString(line + "\r\n")
}
