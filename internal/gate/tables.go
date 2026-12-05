package gate

import "regexp"

// gitValue and ghValue name the global options of git and gh that take a value before the subcommand.
var (
	gitValue = set("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--config-env", "--attr-source")
	ghValue  = set("-R", "--repo", "--hostname")
)

// anyWords names the commands that write no file and run no program, whatever their words are.
var anyWords = set("echo")

// safe names, for each other command that only reads, its short option letters and its long options that neither
// write a file nor run a program. An option outside the list takes the command's pass away, so a new or shortened
// option asks. `[`, test, and printf are shell builtins: their other options can write a variable or evaluate
// arithmetic.
var safe = map[string]struct {
	letters string
	longs   map[string]bool
}{
	"[":      {"defhLrswx", set()},
	"test":   {"defhLrswx", set()},
	"printf": {"", set()},
	"cat":    {"AEbenstTuv", set()},
	"nl": {"abdfhilnprstvwz", set("--body-numbering", "--section-delimiter", "--footer-numbering", "--header-numbering",
		"--line-increment", "--join-blank-lines", "--number-format", "--no-renumber", "--number-separator",
		"--starting-line-number", "--number-width")},
	"head":   {"cnqv", set("--bytes", "--lines")},
	"tail":   {"cnqrv", set("--bytes", "--lines")},
	"wc":     {"Lclmw", set("--bytes", "--chars", "--lines", "--words")},
	"ls":     {"1@ACFGHLRSTUacdefghiklmnopqrstux", set("--color")},
	"stat":   {"FHLcflnqrstx", set("--dereference", "--format", "--printf", "--terse")},
	"cmp":    {"bhilnsxz", set("--quiet", "--silent")},
	"shasum": {"abct", set("--algorithm", "--check")},
	"diff": {"abBcCdEiINqrstTuUwy", set(
		"--brief", "--color", "--ignore-all-space", "--ignore-blank-lines", "--ignore-case", "--ignore-space-change",
		"--new-file", "--recursive", "--side-by-side", "--strip-trailing-cr", "--suppress-common-lines", "--text",
		"--unified", "--width",
	)},
	"grep": {"ABCEFGHIRcehilmnoqrsvwx", set(
		"--color", "--exclude", "--exclude-dir", "--ignore-case", "--include", "--line-number",
	)},
	"rg": {"ABCEFHILMNPSTUVabcdefghijlmnopqrstuvwx.", set(
		"--after-context", "--before-context", "--case-sensitive", "--color", "--column", "--context", "--count",
		"--count-matches", "--files", "--files-with-matches", "--files-without-match", "--fixed-strings", "--follow",
		"--glob", "--heading", "--hidden", "--iglob", "--ignore-case", "--invert-match", "--json", "--line-number",
		"--line-regexp", "--max-columns", "--max-count", "--max-depth", "--multiline", "--multiline-dotall",
		"--no-filename", "--no-heading", "--no-ignore", "--no-line-number", "--null", "--only-matching", "--passthru",
		"--pcre2", "--quiet", "--regexp", "--replace", "--smart-case", "--sort", "--sortr", "--stats", "--text",
		"--trim", "--type", "--type-not", "--unrestricted", "--vimgrep", "--with-filename", "--word-regexp",
	)},
	"fd": {"0HIiseFgaLp1tEdScjqu", set(
		"--absolute-path", "--case-sensitive", "--changed-before", "--changed-within", "--color", "--exclude",
		"--extension", "--fixed-strings", "--follow", "--full-path", "--glob", "--hidden", "--ignore-case",
		"--max-depth", "--no-ignore", "--type", "--unrestricted",
	)},
	"jq": {"CMRSacejnrs", set(
		"--arg", "--argjson", "--args", "--ascii-output", "--color-output", "--compact-output", "--exit-status",
		"--indent", "--join-output", "--jsonargs", "--monochrome-output", "--null-input", "--raw-input",
		"--raw-output", "--rawfile", "--slurp", "--slurpfile", "--sort-keys", "--tab",
	)},
	"git": {"abBcCdDeEfFgGhHiIlLmMnpPqrRsStuUvwWxXz", set(
		"--abbrev", "--abbrev-commit", "--all", "--author", "--branch", "--break", "--cached", "--color",
		"--color-words", "--count", "--date", "--decorate", "--deleted", "--diff-filter", "--exclude-standard",
		"--exit-code", "--first-parent", "--follow", "--format", "--full-history", "--graph", "--grep", "--heading",
		"--ignore-all-space", "--ignore-space-change", "--ignored", "--line-number", "--max-count", "--merges",
		"--modified", "--name-only", "--name-status", "--no-color", "--no-decorate", "--no-index", "--no-merges",
		"--no-patch", "--no-renames", "--numstat", "--oneline", "--others", "--patch", "--porcelain", "--pretty",
		"--quiet", "--raw", "--reverse", "--short", "--shortstat", "--show-function", "--since", "--staged", "--stat",
		"--summary", "--unified", "--until", "--untracked-files", "--word-diff",
	)},
}

// sedRead is the one sed script that only reads: line ranges printed under -n, such as 1,22p or 5p;40,$p. Every
// other script can write a file or run a program, so it takes the pass away.
var sedRead = regexp.MustCompile(`^(?:[0-9]+|\$)(?:,(?:[0-9]+|\$))?p(?:;(?:[0-9]+|\$)(?:,(?:[0-9]+|\$))?p)*$`)

// gitReads names the git subcommands that only read, and gitBefore the options a reading git may carry before one.
var (
	gitReads  = set("status", "diff", "log", "show", "blame", "ls-files", "grep", "cat-file", "ls-tree")
	gitBefore = set("-C", "-P", "--no-pager")
)

// neutral names more commands that change nothing in the shell, whatever their words are: builtins that write no
// variable a command depends on, and programs that run outside the shell. strict names the builtins that stay quiet
// only with their safe options.
var (
	neutral = set("cd", "pushd", "popd", "pwd", "true", "false", "sort", "uniq", "cut", "tr", "column", "sed", "awk", "tee", "date",
		"basename", "dirname", "mkdir")
	strict = set("[", "test", "printf")
)

// readOps names the redirections that only read a file.
var readOps = set("<", "<<", "<<-", "<<<", "<&")

func set(items ...string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		out[item] = true
	}
	return out
}
