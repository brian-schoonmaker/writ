// Command notices prints the licenses of everything built into Writ, which
// have to go along with each binary and image:
//
//	go run ./tools/notices > THIRD_PARTY_LICENSES
//
// That is Go itself, the Go modules writ and writ-controller are linked with on
// any platform there are releases for, and the lab console's npm packages. It
// fails if one of them has no license file, so none goes missing quietly.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const module = "github.com/brian-schoonmaker/writ"

// component is a piece of software someone else wrote.
type component struct {
	name, version, source string
	dir                   string
	files                 []string // relative to dir
}

func main() {
	web := flag.String("web", "web/lab", "the console, with package-lock.json and node_modules")
	platforms := flag.String("platforms", "linux/amd64,linux/arm64,darwin/amd64,darwin/arm64", "what the Go programs are built for")
	flag.Parse()
	if err := run(os.Stdout, *web, strings.Split(*platforms, ",")); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(w io.Writer, web string, platforms []string) error {
	mods, err := goModules(platforms)
	if err != nil {
		return err
	}
	pkgs, err := npmPackages(web)
	if err != nil {
		return err
	}
	return write(w, append(mods, pkgs...))
}

// goModules lists Go, and the modules the released programs are linked with.
func goModules(platforms []string) ([]component, error) {
	root, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, fmt.Errorf("go env: %w", err)
	}
	found := map[string]component{"": {
		name: "Go", version: runtime.Version(), source: "https://go.dev", dir: strings.TrimSpace(string(root)), files: []string{"LICENSE"},
	}}
	for _, p := range platforms {
		goos, goarch, ok := strings.Cut(p, "/")
		if !ok {
			return nil, fmt.Errorf("platform %q: want os/arch", p)
		}
		cmd := exec.Command("go", "list", "-deps", "-json=Dir,Module", module+"/cmd/writ", module+"/cmd/writ-controller")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", p, err)
		}
		for dec := json.NewDecoder(bytes.NewReader(out)); ; {
			var pkg struct {
				Dir    string
				Module *struct {
					Path, Version, Dir string
					Main               bool
				}
			}
			if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, fmt.Errorf("go list for %s: %w", p, err)
			}
			m := pkg.Module
			if m == nil || m.Main {
				continue
			}
			c, ok := found[m.Path]
			if !ok {
				c = component{name: m.Path, version: m.Version, source: "https://pkg.go.dev/" + m.Path + "@" + m.Version, dir: m.Dir}
			}
			// Code copied from elsewhere has its license beside it, so look from
			// the package up to the module.
			for dir := pkg.Dir; ; dir = filepath.Dir(dir) {
				rel, err := filepath.Rel(m.Dir, dir)
				if err != nil || strings.HasPrefix(rel, "..") {
					break
				}
				files, err := licenseFiles(dir)
				if err != nil {
					return nil, err
				}
				for _, f := range files {
					if f = filepath.Join(rel, f); !slices.Contains(c.files, f) {
						c.files = append(c.files, f)
					}
				}
			}
			found[m.Path] = c
		}
	}
	out := make([]component, 0, len(found))
	for _, c := range found {
		out = append(out, c)
	}
	return out, nil
}

// npmPackages lists what the console's own code is bundled with; the tools it
// is built and tested with aren't in the result.
func npmPackages(web string) ([]component, error) {
	b, err := os.ReadFile(filepath.Join(web, "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Version string
			Dev     bool
		}
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		return nil, fmt.Errorf("package-lock.json: %w", err)
	}
	var out []component
	for path, p := range lock.Packages {
		if path == "" || p.Dev {
			continue
		}
		name := path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		c := component{name: name, version: p.Version, source: "https://www.npmjs.com/package/" + name + "/v/" + p.Version, dir: filepath.Join(web, path)}
		if c.files, err = licenseFiles(c.dir); err != nil {
			return nil, fmt.Errorf("%w (run npm ci in %s)", err, web)
		}
		out = append(out, c)
	}
	return out, nil
}

var licenseName = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice|copyright|patents)([-_.].*)?$`)

func licenseFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && licenseName.MatchString(e.Name()) && filepath.Ext(e.Name()) != ".go" {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

func write(w io.Writer, all []component) error {
	slices.SortFunc(all, func(a, b component) int {
		return strings.Compare(a.name+"@"+a.version, b.name+"@"+b.version)
	})
	var out bytes.Buffer
	out.WriteString("Writ is built with the software below. Each part is under its own license, and\n" +
		"its source code is at the address given.\n")
	for _, c := range all {
		if len(c.files) == 0 {
			return fmt.Errorf("%s %s has no license file in %s", c.name, c.version, c.dir)
		}
		slices.Sort(c.files)
		fmt.Fprintf(&out, "\n%s\n%s %s\n%s\n%[1]s\n", strings.Repeat("=", 80), c.name, c.version, c.source)
		for _, f := range c.files {
			b, err := os.ReadFile(filepath.Join(c.dir, f))
			if err != nil {
				return err
			}
			fmt.Fprintf(&out, "\n--- %s ---\n\n%s\n", filepath.ToSlash(f), bytes.TrimSpace(b))
		}
	}
	_, err := w.Write(out.Bytes())
	return err
}
