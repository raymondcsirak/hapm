package config

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// directives lists what the advanced field of a backend can contain, with the
// allowed second words. Nothing here opens a port, reads a file, runs a program
// or starts another section.
var directives = map[string][]string{
	"http-request": {"set-header", "add-header", "del-header", "replace-header", "replace-value", "set-path", "set-pathq", "replace-path",
		"replace-pathq", "set-query", "set-uri", "replace-uri", "set-method", "set-timeout", "deny", "set-var(txn.", "set-var(req."},
	"http-response":       {"set-header", "add-header", "del-header", "replace-header", "replace-value", "set-status", "deny", "set-var(txn.", "set-var(res."},
	"http-after-response": {"set-header", "add-header", "del-header", "replace-header", "replace-value", "set-status"},
	"timeout":             {"server", "connect", "queue", "tunnel", "http-keep-alive"},
	"compression":         {"algo", "type"},
	"option":              {"http-server-close", "http-keep-alive", "redispatch", "allbackups", "abortonclose", "http-no-delay"},
	"http-reuse":          {"never", "safe", "aggressive", "always"},
	"retries":             nil,
	"retry-on":            nil,
	"acl":                 nil,
}

// Words that make an allowed directive read a file or run code.
var (
	forbiddenWord = []string{"-f", "-M", "file", "lf-file", "errorfile", "errorfiles", "default-errorfiles"}
	forbiddenCall = regexp.MustCompile(`(?i)(^|[^a-z0-9_.])(map(_[a-z0-9_]+)?|env)\(|lua\.`)
)

// advancedLines checks the advanced field and returns its lines in a form that
// HAProxy reads exactly as this code did.
func advancedLines(text string) ([]string, error) {
	var lines []string
	var errs []error
	for i, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		words, err := split(line)
		if err == nil && len(words) == 0 {
			continue
		}
		if err == nil {
			err = checkWords(words)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("line %d of the advanced field: %w", i+1, err))
			continue
		}
		for j := range words {
			words[j] = quote(words[j])
		}
		lines = append(lines, strings.Join(words, " "))
	}
	if len(lines) > 100 {
		errs = append(errs, errors.New("the advanced field has more than 100 lines"))
	}
	return lines, errors.Join(errs...)
}

func checkWords(words []string) error {
	seconds, ok := directives[words[0]]
	if !ok {
		names := []string{}
		for name := range directives {
			names = append(names, name)
		}
		slices.Sort(names)
		return fmt.Errorf("%q is not allowed; use one of %s", words[0], strings.Join(names, ", "))
	}
	if len(words) < 2 {
		return fmt.Errorf("%q needs more", words[0])
	}
	if seconds != nil && !slices.ContainsFunc(seconds, func(s string) bool {
		return words[1] == s || strings.HasSuffix(s, ".") && strings.HasPrefix(words[1], s)
	}) {
		return fmt.Errorf("%s %q is not allowed; use one of %s", words[0], words[1], strings.Join(seconds, ", "))
	}
	for _, w := range words[1:] {
		if slices.Contains(forbiddenWord, w) || forbiddenCall.MatchString(w) {
			return fmt.Errorf("%q is not allowed, because it can read files or run code", w)
		}
	}
	return nil
}

// split follows HAProxy's rules for quotes, escapes and comments. It refuses
// what depends on the environment.
func split(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	var quoted rune
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case unicode.IsControl(r) && r != '\t':
			return nil, errors.New("it has a control character")
		case quoted == '\'':
			if r == '\'' {
				quoted = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\\':
			i++
			if i == len(runes) {
				return nil, errors.New("it ends with a backslash")
			}
			// HAProxy knows more escapes, such as \n and \x41. None is needed.
			if !strings.ContainsRune(`\"'# $`, runes[i]) {
				return nil, fmt.Errorf(`write \%c in single quotes`, runes[i])
			}
			word.WriteRune(runes[i])
			inWord = true
		case quoted == '"':
			if r == '$' {
				return nil, errors.New("environment variables are not allowed; use single quotes for a $")
			}
			if r == '"' {
				quoted = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quoted, inWord = r, true
		case r == '#':
			i = len(runes)
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quoted != 0 {
		return nil, errors.New("a quote is not closed")
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:;,=@%+(){}\[\]|!<>*?^&~-]+$`)

func quote(word string) string {
	if plainWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}
