// Package privacy holds the test that keeps private data out of gard's repository: it fails on a home path with a
// user folder, an email address outside the example domains, a cloud account id inside an ARN, a GitHub owner other
// than the module's, and each word of the optional user list $XDG_CONFIG_HOME/gard/private-words.txt.
package privacy

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	homePath    = regexp.MustCompile(`(?:/Users|/home)/[A-Za-z0-9._-]+/|[A-Za-z]:\\Users\\[A-Za-z0-9._-]+\\`)
	email       = regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})`)
	exampleMail = regexp.MustCompile(`(?i)^(?:.+\.)?example\.(?:com|org|net)$`)
	arnAccount  = regexp.MustCompile(`arn:aws[a-z-]*:[a-z0-9-]*:[a-z0-9-]*:([0-9]{12}):`)
	githubOwner = regexp.MustCompile(`github\.com[/:]([A-Za-z0-9-]+)`)
	modulePath  = regexp.MustCompile(`(?m)^module\s+github\.com/([A-Za-z0-9-]+)/`)
)

// placeholderAccounts are the documentation account ids that name no real account.
var placeholderAccounts = map[string]bool{"123456789012": true, "000000000000": true}

// Finding is one piece of private data in a file.
type Finding struct {
	File string
	Line int
	What string
}

func (f Finding) String() string { return fmt.Sprintf("%s:%d: %s", f.File, f.Line, f.What) }

// scan answers every finding in the files, read from root. owner is the module owner's login, the only GitHub owner
// allowed; words are the user's private words.
func scan(root string, files []string, owner string, words []string) ([]Finding, error) {
	var wordPatterns []*regexp.Regexp
	for _, word := range words {
		wordPatterns = append(wordPatterns, regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])`+regexp.QuoteMeta(word)+`(?:$|[^A-Za-z0-9_])`))
	}
	var out []Finding
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			add := func(what string) { out = append(out, Finding{file, i + 1, what}) }
			if m := homePath.FindString(line); m != "" {
				add("a home path with a user folder: " + m)
			}
			for _, m := range email.FindAllStringSubmatch(line, -1) {
				if !exampleMail.MatchString(m[1]) {
					add("an email address: " + m[0])
				}
			}
			for _, m := range arnAccount.FindAllStringSubmatch(line, -1) {
				if !placeholderAccounts[m[1]] {
					add("a cloud account id: " + m[1])
				}
			}
			// go.sum must name each dependency's public module path, so its owners are not private data.
			for _, m := range githubOwner.FindAllStringSubmatch(line, -1) {
				if file != "go.sum" && !strings.EqualFold(m[1], owner) {
					add("a GitHub owner other than the module's: " + m[1])
				}
			}
			for j, re := range wordPatterns {
				if re.MatchString(line) {
					add("a private word: " + words[j])
				}
			}
		}
	}
	return out, nil
}

// privateWords answers the user's private words, one per line, skipping blank lines and # comments. A missing file
// is an empty list.
func privateWords(path string) ([]string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		if word := strings.TrimSpace(s.Text()); word != "" && !strings.HasPrefix(word, "#") {
			out = append(out, word)
		}
	}
	return out, s.Err()
}

func wordsPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "gard", "private-words.txt")
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the test folder")
		}
		dir = parent
	}
}

func TestRepositoryHoldsNoPrivateData(t *testing.T) {
	root := repoRoot(t)
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	m := modulePath.FindSubmatch(mod)
	if m == nil {
		t.Fatal("go.mod names no github.com module owner")
	}
	listing, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("list the repository's files with git: %v; run the test inside a git work tree", err)
	}
	var files []string
	for file := range strings.SplitSeq(string(listing), "\x00") {
		if file != "" {
			if _, err := os.Lstat(filepath.Join(root, file)); err == nil {
				files = append(files, file)
			}
		}
	}
	words, err := privateWords(wordsPath())
	if err != nil {
		t.Fatalf("read the private word list %s: %v; fix or remove it", wordsPath(), err)
	}
	found, err := scan(root, files, string(m[1]), words)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("private data: %s", f)
	}
}

func TestScanFindsEachKind(t *testing.T) {
	// Each planted value is split in this source, so the repository scan never finds it here.
	mac, linux, windows := "/Users/"+"someone/", "/home/"+"someone/", "C:\\Users\\"+"someone\\"
	mail, account, owner := "a.person@"+"mail.invalid.org", "2109876"+"54321", "someone"+"-else"
	root := t.TempDir()
	planted := map[string]string{
		"home.md":    "see " + mac + "code\nok line\n" + windows + "x",
		"linux.txt":  "path " + linux + "x",
		"mail.go":    "// contact " + mail,
		"arn.json":   `"arn:aws:iam::` + account + `:role/x"`,
		"owner.md":   "https://github.com/" + owner + "/tool",
		"word.txt":   "the Secret-Project plan",
		"clean.md":   "user@example.com, /Users/<name>/, arn:aws:ec2:us-east-2:123456789012:instance/i-1, github.com/" + "owner/gard",
		"go.sum":     "github.com/" + owner + "/tool v1.0.0 h1:x=",
		"binary.bin": "\x00" + mac,
	}
	var files []string
	for name, body := range planted {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, name)
	}
	found, err := scan(root, files, "owner", []string{"secret-project"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range found {
		got[f.String()] = true
	}
	for _, want := range []string{
		"home.md:1: a home path with a user folder: " + mac,
		"home.md:3: a home path with a user folder: " + windows,
		"linux.txt:1: a home path with a user folder: " + linux,
		"mail.go:1: an email address: " + mail,
		"arn.json:1: a cloud account id: " + account,
		"owner.md:1: a GitHub owner other than the module's: " + owner,
		"word.txt:1: a private word: secret-project",
	} {
		if !got[want] {
			t.Errorf("missing finding %q in %v", want, found)
		}
	}
	if len(found) != 7 {
		t.Errorf("want 7 findings and none in clean.md or binary.bin, got %v", found)
	}
}

func TestPrivateWordsSkipCommentsAndBlanks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "words.txt")
	if err := os.WriteFile(path, []byte("# names\n\nalpha\n beta \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	words, err := privateWords(path)
	if err != nil || len(words) != 2 || words[0] != "alpha" || words[1] != "beta" {
		t.Errorf("got %v %v", words, err)
	}
	if words, err := privateWords(filepath.Join(t.TempDir(), "none")); err != nil || words != nil {
		t.Errorf("a missing list: got %v %v", words, err)
	}
}
