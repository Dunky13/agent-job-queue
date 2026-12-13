package backend

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Features are the shape of a command without its values, such as flag:-race,
// scope:subset, script:test and cache:cold. They are the only argument data
// learning keeps.

// A single dash takes one letter, so a value glued to a short flag, as in
// -phunter, is never stored. Only go spells whole words with one dash.
var profileFlagName = regexp.MustCompile(`^(?:-[A-Za-z0-9]|--[A-Za-z0-9][A-Za-z0-9-]{0,39})$`)
var profileGoFlagName = regexp.MustCompile(`^-[a-z][a-z-]{0,39}$`)
var profileScriptName = regexp.MustCompile(`^[A-Za-z0-9:_.-]{1,40}$`)
var profileFeatureName = regexp.MustCompile(`^(?:flag:-{1,2}[A-Za-z0-9][A-Za-z0-9-]{0,39}|scope:(?:all|subset)|script:[A-Za-z0-9:_.-]{1,40}|cache:(?:cold|warm))$`)

const maxProfileFlags = 16
const maxProfileFeatures = 32

// Flags whose separate value may name an existing file without narrowing the run.
// shortcut: a fixed list; a value flag missing here can report scope:subset, extend it when seen.
var profileValueFlags = []string{"-o", "-c", "-C", "-f", "--config", "--project", "--outdir", "--outDir", "--out-dir", "--out", "--output", "--cwd", "--prefix", "--file", "--rootdir", "--tsconfig",
	"-tags", "-run", "-skip", "-bench", "-timeout", "-count", "-m", "-k", "-t", "--filter", "--tests", "-scheme", "--workspace"}

// xcodebuild spells its flags with one dash.
var profileXcodeValueFlags = []string{"-scheme", "-destination", "-configuration", "-workspace", "-project", "-target", "-sdk", "-derivedDataPath"}

// profileTakesValue reports that the flag's value is the next argument.
func profileTakesValue(executable, flag string) bool {
	switch executable {
	case "xcodebuild":
		return containsString(profileXcodeValueFlags, flag)
	case "make", "gmake", "just":
		if flag == "-k" || flag == "-m" || flag == "-t" {
			return false
		}
	case "cargo":
		if flag == "--workspace" {
			return false
		}
	case "go":
		if flag == "-c" {
			return false
		}
	}
	return containsString(profileValueFlags, flag)
}

// profileWorkerFlags are the flags that only set how parallel a tool runs.
func profileWorkerFlags(executable string) map[string]bool {
	workers := map[string]bool{}
	if containsString(profileSupportedTools, executable) {
		for _, flag := range []string{"--max-workers", "--maxWorkers", "--workers", "--jobs", "--threads", "--concurrency", "--test-concurrency"} {
			workers[flag] = true
		}
	}
	if executable == "go" {
		workers["-p"] = true
		workers["-parallel"] = true
	}
	if containsString([]string{"make", "gmake", "cargo"}, executable) {
		workers["-j"] = true
	}
	if executable == "pytest" {
		workers["-n"] = true
	}
	return workers
}

var profileSupportedTools = []string{"go", "cargo", "make", "gmake", "npm", "pnpm", "yarn", "npx", "node", "python", "python3", "pytest", "uv"}

// profileWithoutWorkers drops worker-count flags and their values. An opaque
// shell program keeps every argument.
func profileWithoutWorkers(executable string, command []string, opaque bool) []string {
	workers := profileWorkerFlags(executable)
	kept := []string{}
	skip := false
	for _, arg := range command {
		if skip {
			skip = false
			continue
		}
		flag := strings.SplitN(arg, "=", 2)[0]
		if len(workers) > 0 && containsString([]string{"--runInBand", "--run-in-band", "--no-file-parallelism"}, arg) {
			continue
		}
		attached := false
		for _, short := range []string{"-j", "-p", "-n"} {
			if workers[short] && strings.HasPrefix(arg, short) && len(arg) > len(short) {
				_, e := strconv.ParseUint(arg[len(short):], 10, 64)
				attached = attached || e == nil
			}
		}
		if !opaque && (workers[flag] || attached) {
			skip = !strings.Contains(arg, "=") && !attached
		} else {
			kept = append(kept, arg)
		}
	}
	return kept
}

// profileFeatures derives a job's features from its command, its directory and
// its classified tool.
func profileFeatures(argv []string, directory, tool string) []string {
	command, ok := profileUnwrap(argv)
	if !ok || len(command) == 0 {
		return []string{}
	}
	executable := filepath.Base(command[0])
	shell := containsString([]string{"bash", "sh", "zsh", "dash", "fish", "ksh"}, executable)
	python := pythonInterpreter.MatchString(executable)
	makes := executable == "make" || executable == "gmake"
	// Positional arguments are paths that narrow a run only for these. Elsewhere
	// they are tasks, targets, images or test names, so no scope is claimed.
	scoped := (tool == "go" || tool == "javascript" || tool == "python") && executable != "turbo"
	args := profileWithoutWorkers(executable, command[1:], false)
	// How many leading positionals name a subcommand or program rather than a path.
	skipped := 0
	switch {
	case containsString([]string{"go", "cargo", "swift", "npm", "pnpm", "yarn", "bun", "uv", "npx", "docker", "node", "deno", "playwright"}, executable), shell, python:
		skipped = 1
	}
	targets := containsString([]string{"make", "gmake", "just"}, executable)
	scripted := containsString([]string{"npm", "pnpm", "yarn", "bun"}, executable)
	features, scripts := []string{}, []string{}
	flags, positional, subset, run, recipe := 0, 0, false, false, false
	noCache := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if shell && (shellInline.MatchString(arg) || strings.HasPrefix(arg, "--command")) {
			// An inline program is one opaque argument.
			break
		}
		if strings.HasPrefix(arg, "-") {
			name, value, attached := strings.Cut(arg, "=")
			noCache = noCache || containsString([]string{"--no-cache", "--no-build-cache", "--rerun-tasks", "--skip-nx-cache", "--force", "--clean"}, name) ||
				makes && (name == "-B" || name == "--always-make") || executable == "go" && name == "-a" ||
				name == "-count" && (value == "1" || !attached && i+1 < len(args) && args[i+1] == "1")
			if (profileFlagName.MatchString(name) || executable == "go" && profileGoFlagName.MatchString(name)) && flags < maxProfileFlags && !slices.Contains(features, "flag:"+name) {
				features = append(features, "flag:"+name)
				flags++
			}
			if !attached && profileTakesValue(executable, name) {
				i++
				// python -m names the program, so every positional is its own.
				if python && name == "-m" {
					skipped = 0
				}
			}
			// What follows -args, or -- for go, belongs to the test binary.
			if executable == "go" && (name == "-args" || name == "--args" || name == "--") {
				break
			}
			// just --set takes a variable and its value.
			if executable == "just" && name == "--set" {
				i += 2
			}
			continue
		}
		positional++
		if targets {
			// A just recipe's parameters can be secrets, so only its name counts.
			if !strings.Contains(arg, "=") && !recipe {
				recipe = executable == "just"
				if profileScriptName.MatchString(arg) {
					scripts = append(scripts, "script:"+arg)
				}
			}
			continue
		}
		if positional == 1 && scripted && containsString([]string{"test", "t", "start"}, arg) {
			scripts = append(scripts, "script:"+map[string]string{"test": "test", "t": "test", "start": "start"}[arg])
		}
		if positional == 2 && run && scripted && profileScriptName.MatchString(arg) {
			scripts = append(scripts, "script:"+arg)
		}
		// What follows go run's package is the program's own command line.
		if executable == "go" && positional == 2 && skipped == 2 {
			break
		}
		if positional <= skipped {
			if positional == 1 && containsString([]string{"run", "exec", "dlx"}, arg) {
				run = arg == "run"
				skipped = 2
			}
			continue
		}
		subset = subset || profileNarrows(arg, directory)
	}
	features = append(features, scripts[:min(len(scripts), maxProfileFeatures-maxProfileFlags-2)]...)
	if scoped {
		scope := "scope:all"
		if subset {
			scope = "scope:subset"
		}
		features = append(features, scope)
	}
	if cache := profileCacheState(tool, directory, noCache); cache != "" {
		features = append(features, cache)
	}
	slices.Sort(features)
	return slices.Compact(features)
}

// profileNarrows reports that an argument names a path below the workload
// directory, such as a package, a test file or a test selector inside one.
func profileNarrows(arg, directory string) bool {
	path, _, _ := strings.Cut(arg, "::")
	path = strings.TrimSuffix(path, "/...")
	if path == "" || path == "..." {
		return false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(directory, path)
	}
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil {
		return false
	}
	root, e := filepath.EvalSymlinks(directory)
	if e != nil {
		return false
	}
	_, inside := profileUnder(resolved, root)
	return inside && resolved != root
}

// profileCacheDirectories are the build caches each tool keeps in its workload
// directory or repository root. Go's build cache is global, so go has none.
var profileCacheDirectories = map[string][]string{
	"javascript": {".next", ".turbo"},
	"python":     {".pytest_cache"},
	"cargo":      {"target"},
	"swift":      {".build"},
}

// Most JavaScript tools keep no build cache, so a missing one means cold only
// where Next or Turborepo is set up.
var profileCacheMarkers = []string{"turbo.json", "next.config.js", "next.config.mjs", "next.config.ts"}

// profileCacheSearch lists the directory and its parents up to the repository
// root, or the directory alone outside a repository.
func profileCacheSearch(directory string) []string {
	directories := []string{}
	for current := filepath.Clean(directory); ; current = filepath.Dir(current) {
		directories = append(directories, current)
		if _, e := os.Stat(filepath.Join(current, ".git")); e == nil {
			return directories
		}
		if filepath.Dir(current) == current {
			return directories[:1]
		}
	}
}

// profileCacheState is cache:cold, cache:warm or "" when it cannot be told.
func profileCacheState(tool, directory string, noCache bool) string {
	if noCache {
		return "cache:cold"
	}
	names := profileCacheDirectories[tool]
	if len(names) == 0 {
		return ""
	}
	used := tool != "javascript"
	for _, current := range profileCacheSearch(directory) {
		for _, name := range names {
			if info, e := os.Stat(filepath.Join(current, name)); e == nil && info.IsDir() {
				return "cache:warm"
			}
		}
		for _, marker := range profileCacheMarkers {
			if _, e := os.Stat(filepath.Join(current, marker)); e == nil {
				used = true
			}
		}
	}
	if used {
		return "cache:cold"
	}
	return ""
}
