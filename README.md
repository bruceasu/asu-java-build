# asu-java-build

A Go command-line tool for compiling Java sources, building runnable JARs,
generating IDE projects, and packaging a Java runtime with an application.
It automatically uses Maven when the working directory contains `pom.xml`.

## Requirements and build

- **Go 1.25.1 or newer** to build the tool.
- **JDK 8 or newer** with `javac`, `jar`, and `java` on `PATH` for ordinary Java builds.
- **Maven or a Maven Wrapper** for Maven projects and full dependency resolution.
- **JDK 25** with `jdeps`, `jlink`, and `jpackage` on `PATH` for runtime packaging.
- **Spring Boot CLI** for `-spring` project generation.

From this repository root:

```powershell
# Windows
go build -o bin/asu-java-build.exe ./cmd/asu-java-build
.\bin\asu-java-build.exe -h
```

```sh
# Linux / macOS
go build -o bin/asu-java-build ./cmd/asu-java-build
./bin/asu-java-build -h
```

The command package is `./cmd/asu-java-build`; `go build .` does not build this
repository. Put the resulting executable on `PATH` to use the examples below.

## Build a Java application

Run commands from the Java project's root:

```sh
# Scan src/ recursively; infer the main class when there is one source file.
asu-java-build

# Specify the entry point for a project with multiple source files.
asu-java-build -main com.example.Main
java -jar bin/app.jar

# Include dependencies in one JAR.
asu-java-build -main com.example.Main -static

# Customize source, output, and JAR name. Quote paths containing spaces.
asu-java-build -src "source folder" -out output -jarname tool.jar -main Main

# Compile without creating a JAR.
asu-java-build -nojar
```

For standalone projects, compiled classes go into `classes/` beside the source
directory. `-out` selects the JAR output directory (default `bin`), and `-jarname`
defaults to `app.jar`. With multiple sources and no `-main`, compilation succeeds
without creating a JAR. Main-class inference uses the declared package and source
filename; it does not check whether a class defines a main method.

Normal JARs reference dependencies in `lib/` beside the JAR, and those libraries
are copied automatically. Distribute both the JAR and its `lib/` directory.
`-explib` explicitly exports dependencies, including with `-nojar` or `-static`.
Conflicting dependency filenames produce an error rather than overwrite one
another during export.

Fat JARs (`-static`) merge application and dependency contents. Application
entries take precedence, followed by dependencies in collection order. Service
provider files from both application and dependencies are merged and deduplicated;
dependency manifests and signature files are excluded. This is a basic merge,
without class relocation or framework-specific resource transformers. Invalid
dependencies or archive write failures are reported as build errors.

## Dependencies

Standalone projects collect dependencies from:

1. JAR files recursively under `lib/`.
2. `dep.lib`, with one local JAR path or Maven coordinate per line; blank lines
   and lines beginning with `#` are ignored.
3. `//DEPS` declarations in the main source file, or all sources when no source
   matches the selected main class.

```java
//DEPS org.apache.commons:commons-lang3:3.14.0
//DEPS "local libraries/helper.jar"
```

Source directives support local JARs, directories, globs, and Maven coordinates
of the form `group:artifact[:version[:classifier]][@type]`. Local relative paths
are resolved from the working directory. Imported `@pom` BOMs can supply versions.
Maven resolves transitive runtime dependencies when available. Without Maven,
only explicit `group:artifact:version` JARs are resolved from the local Maven
repository or Maven Central; transitive dependencies are unavailable.

See [JBang compatibility](docs/jbang-compatibility.md) and
[dependency examples](dep.lib.example) for more detail.

## Maven projects

Run the tool beside `pom.xml`:

```sh
asu-java-build -main com.example.Main
asu-java-build -main com.example.Main -static
```

The tool runs Maven `clean compile -DskipTests`, then copies runtime dependencies
for JAR packaging. It prefers `mvnw` / `mvnw.cmd` over system Maven. Main classes
can also come from `start-class`, `mainClass`, or plugin configuration in the
local POM. Nested property references are resolved; missing or cyclic references
produce an error. This is local POM parsing, not Maven effective-POM evaluation;
use `-main` for inherited or profile-specific entry points.

This workflow packages `target/classes` directly. It does not run Maven's
`package` phase or Spring Boot's `repackage` goal.

## Runtime app images

```sh
asu-java-build -main com.example.Main -static -runtime
asu-java-build -jar path/to/app.jar -runtime -runtime-app-name MyApp
```

`-jar` validates an existing JAR and skips compilation and JAR creation. It does
not copy or rename that JAR. `-runtime` uses `jdeps`, `jlink`, and `jpackage` to
create an app image for the current operating system.

| Option | Default / purpose |
| --- | --- |
| `-runtime-app-name` | JAR filename without its extension |
| `-runtime-main-class` | Override the selected or manifest main class |
| `-runtime-image-dir` | `<out>/runtime`; must not already exist |
| `-runtime-dist-dir` | `<out>/dist` |
| `-runtime-java-opts` | `-Xms256m;-Xmx1g`; separate options with semicolons |
| `-runtime-add-modules` | `jdk.unsupported,java.naming` |
| `-runtime-win-console` | `true` on Windows; use `=false` to disable |

Runtime packaging stages the application JAR and adjacent `lib/` directory in a
temporary input directory, excluding generated runtime and distribution output.
Keep external application files needed at runtime in `lib/`, or distribute them
separately. Use fresh runtime and distribution paths for subsequent builds;
the tool does not delete an existing runtime-image directory. Module analysis
cannot reliably discover reflective or dynamically loaded modules, so add these
with `-runtime-add-modules` when needed.

## Generate project files

Every generator flag requires a folder argument:

```sh
asu-java-build -vsc my-project
asu-java-build -eclipse my-project
asu-java-build -idea my-project
asu-java-build -maven my-maven-project
asu-java-build -spring my-spring-project
```

Use `.` to target the current directory for IDE settings. VS Code generation
preserves an existing `src/Main.java`; generated IDE configuration files are
rewritten. Maven and Spring generators prompt for project details and require
their external tools. Generators also update `.gitignore`, initialize Git when
needed, and may stage a generated subdirectory in an enclosing repository.

## Verification

```sh
go test ./...
go vet ./...
```

Regression tests cover manifest continuation and URL escaping, source paths with
spaces, runnable JAR dependencies, fat-JAR merging and failure handling, Maven
property resolution, packaging into `target`, runtime input isolation, and
preservation of existing sample sources. Tests requiring Java tools skip when
`javac`, `jar`, or `java` is unavailable. They use temporary files and local test
dependencies, without Maven downloads.

The tests do not exercise Maven downloads, Spring project generation, or a full
JDK 25 app-image build. `scripts/test-all.ps1` is a separate example-based smoke
script requiring additional tools and dependencies.

For the longer bilingual guide, see
[asu-java-build-README.md](asu-java-build-README.md).
