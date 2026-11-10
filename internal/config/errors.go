package config

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// decodeError rewrites the toml library's errors as "path:line:col: what",
// the way compilers report them, with type names a config author knows.
func decodeError(err error, src, path string) error {
	var pe toml.ParseError
	if errors.As(err, &pe) {
		line := pe.Position.Line
		col := pe.Position.Start - lineStart(src, line) + 1
		if col < 1 {
			return fmt.Errorf("%s:%d: %s", path, line, pe.Message)
		}
		return fmt.Errorf("%s:%d:%d: %s", path, line, col, pe.Message)
	}
	// Type mismatches come as plain errors:
	// toml: line 3 (last key "refresh_seconds"): incompatible types: TOML
	// value has type string; destination has type integer
	if m := typeErrRe.FindStringSubmatch(err.Error()); m != nil {
		return fmt.Errorf("%s:%s: %s should be %s, not %s", path, m[1], m[2], typeName(m[4]), typeName(m[3]))
	}
	return fmt.Errorf("%s: %s", path, strings.TrimPrefix(err.Error(), "toml: "))
}

var typeErrRe = regexp.MustCompile(`^toml: line (\d+) \(last key "([^"]*)"\): incompatible types: TOML value has type (.+); destination has type (.+)$`)

// typeName turns the library's Go-flavored type names into TOML's.
func typeName(t string) string {
	switch {
	case t == "string":
		return "a string (in quotes)"
	case t == "bool":
		return "true or false"
	case t == "int64", t == "integer":
		return "a whole number"
	case t == "float64", t == "float":
		return "a number"
	case strings.HasPrefix(t, "[]"), t == "slice", t == "array":
		return "a list [...]"
	case strings.HasPrefix(t, "map"), t == "struct", t == "table":
		return "a table"
	}
	return t
}

// lineStart is the byte offset where 1-based line n starts.
func lineStart(src string, n int) int {
	off := 0
	for i := 1; i < n; i++ {
		nl := strings.IndexByte(src[off:], '\n')
		if nl < 0 {
			return off
		}
		off += nl + 1
	}
	return off
}

// unknownKey explains a key config.toml doesn't use, with the line it's on
// when it can be found and the keys that would be valid there.
func unknownKey(key toml.Key, src, path string) error {
	where := path
	name := key[len(key)-1]
	if line := findKeyLine(src, key); line > 0 {
		where = fmt.Sprintf("%s:%d", path, line)
	}
	if len(key) == 1 {
		return fmt.Errorf("%s: unknown setting %q; settings are %s", where, name, strings.Join(tomlKeys(reflect.TypeFor[File]()), ", "))
	}
	parent := key[len(key)-2]
	msg := fmt.Sprintf("%s: [[%s]] has no %q", where, parent, name)
	if t, ok := fieldType(reflect.TypeFor[File](), key[:len(key)-1]); ok {
		msg += "; use " + orList(tomlKeys(t))
	}
	// TOML puts every key after a [[section]] header into that section, so
	// a top-level setting written below one lands here.
	if len(key) == 2 && isTopLevel(name) {
		msg += fmt.Sprintf(". %s is a top-level setting: move it above the first [[...]] section", name)
	}
	return errors.New(msg)
}

func isTopLevel(name string) bool {
	for _, k := range tomlKeys(reflect.TypeFor[File]()) {
		if k == name {
			return true
		}
	}
	return false
}

// tomlKeys lists a struct's TOML keys, leaving out legacy ones.
func tomlKeys(t reflect.Type) []string {
	var out []string
	for f := range t.Fields() {
		tag := f.Tag.Get("toml")
		if tag == "" || tag == "-" || strings.HasPrefix(f.Name, "Legacy") {
			continue
		}
		out = append(out, tag)
	}
	return out
}

// fieldType follows a key path down File's fields (through slices) to the
// struct it names.
func fieldType(t reflect.Type, path []string) (reflect.Type, bool) {
	for _, name := range path {
		found := false
		for f := range t.Fields() {
			if f.Tag.Get("toml") == name {
				t = f.Type
				found = true
				break
			}
		}
		if !found {
			return nil, false
		}
		for t.Kind() == reflect.Slice || t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, false
		}
	}
	return t, true
}

func orList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}

// findKeyLine is the 1-based line where key's last part is written as a key
// (name = ..., [name], [[name]], or inside an inline table), or 0. For a
// nested key it looks only after the first header of its parent.
func findKeyLine(src string, key toml.Key) int {
	name := regexp.QuoteMeta(key[len(key)-1])
	re := regexp.MustCompile(`(^|[\s{,.\[])("?)` + name + `("?)\s*(=|\])`)
	var parentHeader *regexp.Regexp
	if len(key) > 1 {
		parentHeader = regexp.MustCompile(`^\s*\[\[?\s*` + regexp.QuoteMeta(key[0]) + `\s*\]`)
	}
	inParent := parentHeader == nil
	for i, line := range strings.Split(src, "\n") {
		code := stripComment(line)
		if !inParent {
			if parentHeader.MatchString(code) || strings.HasPrefix(strings.TrimSpace(code), key[0]) {
				inParent = true
			} else {
				continue
			}
		}
		if re.MatchString(code) {
			return i + 1
		}
	}
	return 0
}

// stripComment cuts a # comment off a line, leaving # inside strings.
func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			return line[:i]
		}
	}
	return line
}
