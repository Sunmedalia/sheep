package syntax

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// OutlineSymbol describes a top-level or member declaration with 0-based inclusive line bounds.
type OutlineSymbol struct {
	Kind      string
	Name      string
	StartLine int
	EndLine   int
}

// CompletionSymbol describes a named declaration indexed for RepoMap.
type CompletionSymbol struct {
	Name    string
	Owner   string
	Detail  string
	IsLocal bool
}

// Document holds parsed outline information for one source file.
type Document struct {
	path    string
	source  []byte
	symbols []OutlineSymbol
}

// Open parses source declarations for path. Returns nil for unsupported binary/unknown formats.
func Open(path string, source []byte) *Document {
	if !IsOutlineSupported(path) {
		return nil
	}
	syms := outlineSource(path, source)
	return &Document{
		path:    path,
		source:  source,
		symbols: syms,
	}
}

func (d *Document) Close() {}

// Outline returns up to maxSymbols declarations and whether the result was truncated.
func (d *Document) Outline(maxSymbols int) ([]OutlineSymbol, bool) {
	if d == nil {
		return nil, false
	}
	if maxSymbols > 0 && len(d.symbols) > maxSymbols {
		out := make([]OutlineSymbol, maxSymbols)
		copy(out, d.symbols[:maxSymbols])
		return out, true
	}
	out := make([]OutlineSymbol, len(d.symbols))
	copy(out, d.symbols)
	return out, false
}

// ScanCodeDeclarations extracts top-level and member declarations for RepoMap indexing.
func ScanCodeDeclarations(path string, source []byte) []CompletionSymbol {
	syms := outlineSource(path, source)
	out := make([]CompletionSymbol, 0, len(syms))
	for _, s := range syms {
		owner, name := "", s.Name
		if dot := strings.LastIndexByte(s.Name, '.'); dot > 0 {
			owner = s.Name[:dot]
			name = s.Name[dot+1:]
		} else if sep := strings.LastIndex(s.Name, "::"); sep > 0 {
			owner = s.Name[:sep]
			name = s.Name[sep+2:]
		}
		out = append(out, CompletionSymbol{
			Name:   name,
			Owner:  owner,
			Detail: s.Kind,
		})
	}
	return out
}

// IsOutlineSupported reports whether path has a supported declaration outliner.
func IsOutlineSupported(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go", ".py", ".pyi", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs",
		".rs", ".c", ".cc", ".cpp", ".h", ".hpp", ".java", ".kt", ".cs", ".swift", ".rb", ".php", ".sh", ".bash", ".zsh":
		return true
	}
	return false
}

func outlineSource(path string, source []byte) []OutlineSymbol {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".go":
		if syms, ok := outlineGo(path, source); ok {
			return syms
		}
	case ".py", ".pyi":
		return outlinePython(string(source))
	case ".rb":
		return outlineRuby(string(source))
	}
	return outlineBraceLanguage(ext, string(source))
}

func outlineGo(path string, source []byte) ([]OutlineSymbol, bool) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, 0)
	if err != nil && file == nil {
		return nil, false
	}
	var out []OutlineSymbol
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			start := fset.Position(d.Pos()).Line - 1
			end := fset.Position(d.End()).Line - 1
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := exprTypeName(d.Recv.List[0].Type)
				out = append(out, OutlineSymbol{
					Kind:      "method",
					Name:      fmt.Sprintf("%s.%s()", recv, d.Name.Name),
					StartLine: start,
					EndLine:   end,
				})
			} else {
				out = append(out, OutlineSymbol{
					Kind:      "func",
					Name:      d.Name.Name + "()",
					StartLine: start,
					EndLine:   end,
				})
			}
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, spec := range d.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				kind := "type"
				switch ts.Type.(type) {
				case *ast.StructType:
					kind = "struct"
				case *ast.InterfaceType:
					kind = "interface"
				}
				start := fset.Position(ts.Pos()).Line - 1
				end := fset.Position(ts.End()).Line - 1
				out = append(out, OutlineSymbol{
					Kind:      kind,
					Name:      ts.Name.Name,
					StartLine: start,
					EndLine:   end,
				})
			}
		}
	}
	return out, true
}

func exprTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}

var (
	rePyClass = regexp.MustCompile(`^(\s*)class\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePyDef   = regexp.MustCompile(`^(\s*)(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)`)
)

func outlinePython(src string) []OutlineSymbol {
	lines := splitLines(src)
	var out []OutlineSymbol
	type classFrame struct {
		name   string
		indent int
	}
	var stack []classFrame

	findEnd := func(start, indent int) int {
		end := start
		for j := start + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			ind := leadingIndent(lines[j])
			if ind <= indent {
				break
			}
			end = j
		}
		return end
	}

	popToIndent := func(ind int) {
		for len(stack) > 0 && ind <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
	}
	qualify := func(name string) string {
		if len(stack) == 0 {
			return name
		}
		parts := make([]string, 0, len(stack)+1)
		for _, f := range stack {
			parts = append(parts, f.name)
		}
		parts = append(parts, name)
		return strings.Join(parts, ".")
	}

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := rePyClass.FindStringSubmatch(line); m != nil {
			ind := leadingIndent(line)
			popToIndent(ind)
			qname := qualify(m[2])
			out = append(out, OutlineSymbol{
				Kind:      "class",
				Name:      qname,
				StartLine: i,
				EndLine:   findEnd(i, ind),
			})
			stack = append(stack, classFrame{name: m[2], indent: ind})
			continue
		}
		if m := rePyDef.FindStringSubmatch(line); m != nil {
			ind := leadingIndent(line)
			popToIndent(ind)
			kind := "func"
			name := m[2] + "()"
			if len(stack) > 0 {
				kind = "method"
				name = qualify(m[2]) + "()"
			}
			out = append(out, OutlineSymbol{
				Kind:      kind,
				Name:      name,
				StartLine: i,
				EndLine:   findEnd(i, ind),
			})
		}
	}
	return out
}

var (
	reRbModule = regexp.MustCompile(`^\s*module\s+([A-Z][A-Za-z0-9_:]*)`)
	reRbClass  = regexp.MustCompile(`^\s*class\s+([A-Z][A-Za-z0-9_:]*)`)
	reRbDef    = regexp.MustCompile(`^\s*def\s+((?:self\.)?[A-Za-z_][A-Za-z0-9_]*[!?=]?)`)
	reRbOpener = regexp.MustCompile(`^\s*(?:module|class|def|if|unless|case|while|until|for|begin)\b`)
	reRbDo     = regexp.MustCompile(`\bdo(?:\s*\|[^|]*\|)?\s*(?:#.*)?$`)
	reRbEnd    = regexp.MustCompile(`^\s*end\b`)
)

func outlineRuby(src string) []OutlineSymbol {
	lines := splitLines(src)
	var out []OutlineSymbol
	type rbFrame struct {
		name   string
		endRow int
	}
	var owners []rbFrame

	findRubyEnd := func(start int) int {
		depth := 0
		for j := start; j < len(lines); j++ {
			code := stripHashComment(lines[j])
			if strings.TrimSpace(code) == "" {
				continue
			}
			// Ruby single-line endless method: def foo = expr
			if j == start && reRbDef.MatchString(code) && strings.Contains(code, "=") && !strings.Contains(code, "==") && !strings.HasSuffix(strings.TrimSpace(code), "do") {
				if idx := strings.Index(code, ")"); idx >= 0 && strings.Contains(code[idx:], "=") {
					return start
				}
			}
			if reRbOpener.MatchString(code) {
				depth++
			}
			if reRbDo.MatchString(code) {
				depth++
			}
			if reRbEnd.MatchString(code) {
				depth--
				if depth <= 0 {
					return j
				}
			}
		}
		return start
	}

	popExpired := func(row int) {
		for len(owners) > 0 && row > owners[len(owners)-1].endRow {
			owners = owners[:len(owners)-1]
		}
	}
	qualify := func(name string) string {
		if len(owners) == 0 {
			return name
		}
		return owners[len(owners)-1].name + "." + name
	}

	for i, line := range lines {
		popExpired(i)
		code := stripHashComment(line)
		if strings.TrimSpace(code) == "" {
			continue
		}
		if m := reRbModule.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			q := qualify(m[1])
			out = append(out, OutlineSymbol{Kind: "module", Name: q, StartLine: i, EndLine: end})
			owners = append(owners, rbFrame{name: q, endRow: end})
			continue
		}
		if m := reRbClass.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			q := qualify(m[1])
			out = append(out, OutlineSymbol{Kind: "class", Name: q, StartLine: i, EndLine: end})
			owners = append(owners, rbFrame{name: q, endRow: end})
			continue
		}
		if m := reRbDef.FindStringSubmatch(code); m != nil {
			end := findRubyEnd(i)
			kind := "func"
			name := m[1] + "()"
			if len(owners) > 0 {
				kind = "method"
				name = qualify(m[1]) + "()"
			}
			out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
		}
	}
	return out
}

func leadingIndent(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' {
			n++
		} else if line[i] == '\t' {
			n += 4
		} else {
			break
		}
	}
	return n
}

func splitLines(src string) []string {
	return strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
}

func stripHashComment(line string) string {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if esc {
			esc = false
			continue
		}
		if (inSingle || inDouble) && ch == '\\' {
			esc = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		} else if ch == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}

type commentMode uint8

const (
	commentCStyle commentMode = iota // // and /* */
	commentHash                      // #
	commentPHP                       // //, /* */, and #
)

func commentModeForExt(ext string) commentMode {
	switch ext {
	case ".sh", ".bash", ".zsh":
		return commentHash
	case ".php":
		return commentPHP
	default:
		return commentCStyle
	}
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }
func isASCIIHex(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// isSingleQuoteLiteralStart distinguishes actual character/string literals from
// Rust lifetimes ('a, 'static, '_) and C++14 digit separators (1'000).
func isSingleQuoteLiteralStart(ext, line string, k int) bool {
	// C++14 numeric digit separator: e.g. 1'000, 0xFF'FF, 0b1010'0101.
	if k > 0 && k+1 < len(line) && isASCIIHex(line[k-1]) && isASCIIHex(line[k+1]) {
		switch ext {
		case ".c", ".cc", ".cpp", ".h", ".hpp":
			p := k - 1
			for p > 0 && (isASCIIHex(line[p-1]) || line[p-1] == '\'' || line[p-1] == 'x' || line[p-1] == 'X' || line[p-1] == 'b' || line[p-1] == 'B') {
				p--
			}
			if isASCIIDigit(line[p]) && (p == 0 || !isIdentChar(line[p-1])) {
				return false
			}
		}
	}
	if ext == ".rs" {
		// Rust char literal is either '<single-rune>' or '\...'. Lifetimes like 'a, 'static, '_ have no closing quote.
		if k+1 >= len(line) {
			return false
		}
		if line[k+1] == '\\' {
			return k+3 < len(line)
		}
		_, sz := utf8.DecodeRuneInString(line[k+1:])
		return sz > 0 && k+1+sz < len(line) && line[k+1+sz] == '\''
	}
	return true
}

// parseRustImplTarget extracts the target type name from a Rust impl header,
// handling nested generics and trait impls (e.g. `impl<T: Foo<Bar>> Trait<A, B> for Target<T>`).
func parseRustImplTarget(line string) (string, bool) {
	loc := reRsImplHd.FindStringIndex(line)
	if loc == nil {
		return "", false
	}
	rest := strings.TrimSpace(line[loc[1]:])
	// Skip leading generic parameter list `<...>` with balanced angle brackets.
	if strings.HasPrefix(rest, "<") {
		depth := 0
		end := -1
		for i := 0; i < len(rest); i++ {
			switch rest[i] {
			case '<':
				depth++
			case '>':
				if i > 0 && (rest[i-1] == '-' || rest[i-1] == '=') {
					continue
				}
				depth--
				if depth == 0 {
					end = i + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return "", false
		}
		rest = strings.TrimSpace(rest[end:])
	}

	// Trim at `{`, `;`, `//`, or top-level `where`, while finding top-level `for`.
	depth := 0
	forAfter := -1
	headerEnd := len(rest)
	for i := 0; i < len(rest); i++ {
		ch := rest[i]
		if ch == '/' && i+1 < len(rest) && rest[i+1] == '/' {
			headerEnd = i
			break
		}
		if ch == '<' {
			depth++
			continue
		}
		if ch == '>' {
			if i > 0 && (rest[i-1] == '-' || rest[i-1] == '=') {
				continue
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		if depth != 0 {
			continue
		}
		if ch == '{' || ch == ';' {
			headerEnd = i
			break
		}
		if ch == 'w' && strings.HasPrefix(rest[i:], "where") &&
			(i == 0 || !isIdentChar(rest[i-1])) &&
			(i+5 == len(rest) || !isIdentChar(rest[i+5])) {
			headerEnd = i
			break
		}
		if ch == 'f' && strings.HasPrefix(rest[i:], "for") &&
			(i == 0 || !isIdentChar(rest[i-1])) &&
			(i+3 < len(rest) && !isIdentChar(rest[i+3]) && rest[i+3] != '<') {
			forAfter = i + 3
		}
	}
	target := rest[:headerEnd]
	if forAfter >= 0 && forAfter < headerEnd {
		target = rest[forAfter:headerEnd]
	}
	target = strings.TrimSpace(target)
	// Strip leading reference/pointer/mut/lifetime/dyn prefixes.
	for {
		target = strings.TrimSpace(target)
		switch {
		case strings.HasPrefix(target, "&"):
			target = target[1:]
		case strings.HasPrefix(target, "*"):
			target = target[1:]
		case strings.HasPrefix(target, "!"):
			target = target[1:]
		case strings.HasPrefix(target, "'"):
			j := 1
			for j < len(target) && isIdentChar(target[j]) {
				j++
			}
			target = target[j:]
		case strings.HasPrefix(target, "mut") && len(target) > 3 && !isIdentChar(target[3]):
			target = target[3:]
		case strings.HasPrefix(target, "const") && len(target) > 5 && !isIdentChar(target[5]):
			target = target[5:]
		case strings.HasPrefix(target, "dyn") && len(target) > 3 && !isIdentChar(target[3]):
			target = target[3:]
		default:
			goto extractIdent
		}
	}
extractIdent:
	target = strings.TrimSpace(target)
	if target == "" {
		return "", false
	}
	j := 0
	for j < len(target) && (isIdentChar(target[j]) || target[j] == ':') {
		j++
	}
	name := strings.Trim(target[:j], ":")
	if name == "" {
		return "", false
	}
	return name, true
}

// findBraceEnd locates the closing '}' matching the first '{' of a declaration
// starting on line start, skipping string literals and comments, and aborting
// early on braceless declarations (terminated by ';' before any '{', or with no
// opening '{' within the declaration header).
func findBraceEnd(lines []string, start int, cm commentMode, ext string) int {
	depth := 0
	seen := false
	inBlockComment := false
	inString := byte(0)

	for j := start; j < len(lines); j++ {
		line := lines[j]
		if !seen && j-start > 4 {
			return start
		}
		for k := 0; k < len(line); k++ {
			ch := line[k]
			if inBlockComment {
				if ch == '*' && k+1 < len(line) && line[k+1] == '/' {
					inBlockComment = false
					k++
				}
				continue
			}
			if inString != 0 {
				if ch == '\\' && inString != '`' {
					k++
					continue
				}
				if ch == inString {
					inString = 0
				}
				continue
			}
			if cm != commentHash && ch == '/' && k+1 < len(line) {
				if line[k+1] == '/' {
					break
				}
				if line[k+1] == '*' {
					inBlockComment = true
					k++
					continue
				}
			}
			if (cm == commentHash || cm == commentPHP) && ch == '#' {
				break
			}
			if ch == '"' || (ch == '\'' && isSingleQuoteLiteralStart(ext, line, k)) || (ch == '`' && cm == commentCStyle) {
				inString = ch
				continue
			}
			if ch == '{' {
				depth++
				seen = true
			} else if ch == '}' {
				depth--
				if seen && depth <= 0 {
					return j
				}
			} else if ch == ';' && !seen {
				// Braceless declaration (e.g. TS type alias, C prototype, Java abstract method).
				return j
			}
		}
		// Single-line quotes (except JS template literals `) reset on EOL.
		if inString != '`' {
			inString = 0
		}
	}
	return start
}

var controlKeywords = map[string]bool{
	"if": true, "else": true, "for": true, "foreach": true, "while": true,
	"switch": true, "case": true, "catch": true, "finally": true, "return": true,
	"throw": true, "new": true, "delete": true, "sizeof": true, "typeof": true,
	"synchronized": true, "lock": true, "using": true, "when": true, "do": true,
	"try": true, "assert": true, "defer": true, "guard": true, "super": true, "this": true,
}

var (
	// TypeScript / JavaScript
	reTSFunc   = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSArrow  = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=>`)
	reTSFnExpr = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?function\b`)
	reTSClass  = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(class|interface|type|enum|namespace)\s+([A-Za-z_$][A-Za-z0-9_$]*)`)
	reTSMethod = regexp.MustCompile(`^\s+(?:(?:public|private|protected|static|readonly|abstract|override|async|get|set)\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*(?:<[^>]+>)?\s*\([^)]*\)\s*(?::[^{;]+)?\{`)

	// Rust
	reRsDecl   = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:default\s+)?(?:const\s+)?(?:async\s+)?(?:unsafe\s+)?(?:extern\s+(?:"[^"]*"\s+)?)?(fn|struct|enum|trait|type|mod)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRsImplHd = regexp.MustCompile(`^\s*(?:unsafe\s+)?impl\b`)
	reRsMacro  = regexp.MustCompile(`^\s*macro_rules!\s+([A-Za-z_][A-Za-z0-9_]*)`)

	// C / C++
	reCppNS    = regexp.MustCompile(`^\s*namespace\s+([A-Za-z_][A-Za-z0-9_:]*)`)
	reCppType  = regexp.MustCompile(`^\s*(?:template\s*<[^>]*>\s*)?(?:typedef\s+)?(class|struct|union|enum(?:\s+(?:class|struct))?)\s+(?:[A-Za-z0-9_]+\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?::|\{|final\b|;)`)
	reCppUsing = regexp.MustCompile(`^\s*using\s+([A-Za-z_][A-Za-z0-9_]*)\s*=`)
	reCppFunc  = regexp.MustCompile(`^\s*(?:(?:static|inline|virtual|extern|constexpr|consteval|explicit|friend|unsigned|signed|struct|class|typename|const|volatile)\s+)*[A-Za-z_][A-Za-z0-9_:<>*&\s]*?\b([A-Za-z_~][A-Za-z0-9_:]*(?:::[A-Za-z_~][A-Za-z0-9_]*)?)\s*\([^;]*\)\s*(?:const\s*)?(?:noexcept(?:\([^)]*\))?\s*)?(?:override\s*)?(?:final\s*)?(?:->\s*[^{]+)?\{`)

	// Java / C#
	reJavaCSType   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|final|abstract|sealed|partial|readonly|unsafe|ref|strictfp|non-sealed)\s+)*(class|interface|enum|record|struct|namespace|@interface)\s+([A-Za-z_][A-Za-z0-9_.]*)`)
	reJavaCSMethod = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|final|abstract|virtual|override|sealed|async|extern|unsafe|synchronized|native|default|new)\s+)+(?:<[^>]+>\s+)?(?:[A-Za-z_][A-Za-z0-9_<>\[\]?,.\s]*?\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]+>)?\s*\([^;]*\)\s*(?:throws\s+[^{;]+)?(?:where\s+[^{;]+)?(?:\{|=>|;)`)

	// Kotlin
	reKtType = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|open|final|abstract|sealed|data|value|inline|inner|enum|annotation|expect|actual|companion)\s+)*(class|interface|object|typealias)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reKtFun  = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|open|final|abstract|override|suspend|inline|tailrec|operator|infix|external|expect|actual)\s+)*fun\s+(?:<[^>]+>\s+)?(?:([A-Za-z_][A-Za-z0-9_<>?]*)\.)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

	// Swift
	reSwiftType = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open|final|indirect|nonisolated|@\w+(?:\([^)]*\))?)\s+)*(class|struct|enum|protocol|actor|extension|typealias)\s+([A-Za-z_][A-Za-z0-9_.]*)`)
	reSwiftFunc = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open|static|class|final|override|mutating|nonmutating|async|nonisolated|@\w+(?:\([^)]*\))?)\s+)*func\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reSwiftInit = regexp.MustCompile(`^\s*(?:(?:public|private|fileprivate|internal|open|required|convenience|override)\s+)*(init[?!]?|deinit)\b`)

	// PHP
	rePhpNS   = regexp.MustCompile(`^\s*namespace\s+([A-Za-z_\\][A-Za-z0-9_\\]*)`)
	rePhpType = regexp.MustCompile(`^\s*(?:(?:abstract|final|readonly)\s+)*(class|interface|trait|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	rePhpFunc = regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|abstract|final)\s+)*function\s+&?\s*([A-Za-z_][A-Za-z0-9_]*)`)

	// Shell
	reShFunc = regexp.MustCompile(`^\s*(?:function\s+([A-Za-z_][A-Za-z0-9_-]*)(?:\s*\(\s*\))?|([A-Za-z_][A-Za-z0-9_-]*)\s*\(\s*\))\s*(?:\{|$)`)
)

func outlineBraceLanguage(ext, src string) []OutlineSymbol {
	lines := splitLines(src)
	cm := commentModeForExt(ext)
	var out []OutlineSymbol

	type scopeFrame struct {
		name   string
		endRow int
	}
	var scopes []scopeFrame
	popScopes := func(row int) {
		for len(scopes) > 0 && row > scopes[len(scopes)-1].endRow {
			scopes = scopes[:len(scopes)-1]
		}
	}
	qualify := func(name string) string {
		if len(scopes) == 0 {
			return name
		}
		return scopes[len(scopes)-1].name + "." + name
	}

	inBlockComment := false
	for i, line := range lines {
		popScopes(i)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if cm != commentHash {
			if inBlockComment {
				if idx := strings.Index(trimmed, "*/"); idx >= 0 {
					inBlockComment = false
				}
				continue
			}
			if strings.HasPrefix(trimmed, "/*") {
				if !strings.Contains(trimmed, "*/") {
					inBlockComment = true
				}
				continue
			}
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
		}
		if (cm == commentHash || cm == commentPHP) && strings.HasPrefix(trimmed, "#") {
			continue
		}

		switch ext {
		case ".rs":
			if m := reRsDecl.FindStringSubmatch(line); m != nil {
				kind, name := m[1], m[2]
				end := findBraceEnd(lines, i, cm, ext)
				if kind == "fn" {
					if len(scopes) > 0 {
						kind = "method"
						name = qualify(name) + "()"
					} else {
						name += "()"
					}
				} else if kind == "trait" || kind == "mod" {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
			} else if target, ok := parseRustImplTarget(line); ok {
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: "impl", Name: target, StartLine: i, EndLine: end})
				scopes = append(scopes, scopeFrame{name: target, endRow: end})
			} else if m := reRsMacro.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "macro", Name: m[1] + "!", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			}

		case ".sh", ".bash", ".zsh":
			if m := reShFunc.FindStringSubmatch(line); m != nil {
				name := m[1]
				if name == "" {
					name = m[2]
				}
				if name != "" && !controlKeywords[name] {
					out = append(out, OutlineSymbol{Kind: "func", Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
				}
			}

		case ".c", ".cc", ".cpp", ".h", ".hpp":
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if m := reCppNS.FindStringSubmatch(line); m != nil {
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: "namespace", Name: m[1], StartLine: i, EndLine: end})
				scopes = append(scopes, scopeFrame{name: m[1], endRow: end})
			} else if m := reCppType.FindStringSubmatch(line); m != nil {
				kind := strings.Fields(m[1])[0]
				end := findBraceEnd(lines, i, cm, ext)
				name := m[2]
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i && (kind == "class" || kind == "struct") {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := reCppUsing.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "type", Name: m[1], StartLine: i, EndLine: i})
			} else if m := reCppFunc.FindStringSubmatch(line); m != nil {
				name := m[1]
				base := name
				if idx := strings.LastIndex(base, "::"); idx >= 0 {
					base = base[idx+2:]
				}
				if !controlKeywords[base] {
					kind := "func"
					if strings.Contains(name, "::") {
						kind = "method"
					} else if len(scopes) > 0 {
						kind = "method"
						name = qualify(name)
					}
					out = append(out, OutlineSymbol{Kind: kind, Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
				}
			}

		case ".java", ".cs":
			if m := reJavaCSType.FindStringSubmatch(line); m != nil {
				kind, name := strings.TrimPrefix(m[1], "@"), m[2]
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i && kind != "namespace" {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := reJavaCSMethod.FindStringSubmatch(line); m != nil {
				name := m[1]
				if !controlKeywords[name] {
					kind := "method"
					if len(scopes) == 0 {
						kind = "func"
					} else {
						name = qualify(name)
					}
					out = append(out, OutlineSymbol{Kind: kind, Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
				}
			}

		case ".kt":
			if m := reKtType.FindStringSubmatch(line); m != nil {
				kind, name := m[1], m[2]
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i && kind != "typealias" {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := reKtFun.FindStringSubmatch(line); m != nil {
				recv, name := m[1], m[2]
				kind := "func"
				if recv != "" {
					kind = "method"
					name = recv + "." + name
				} else if len(scopes) > 0 {
					kind = "method"
					name = qualify(name)
				}
				out = append(out, OutlineSymbol{Kind: kind, Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			}

		case ".swift":
			if m := reSwiftType.FindStringSubmatch(line); m != nil {
				kind, name := m[1], m[2]
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i && kind != "typealias" {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := reSwiftFunc.FindStringSubmatch(line); m != nil {
				name := m[1]
				kind := "func"
				if len(scopes) > 0 {
					kind = "method"
					name = qualify(name)
				}
				out = append(out, OutlineSymbol{Kind: kind, Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			} else if m := reSwiftInit.FindStringSubmatch(line); m != nil {
				name := m[1]
				if len(scopes) > 0 {
					name = qualify(name)
				}
				out = append(out, OutlineSymbol{Kind: "method", Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			}

		case ".php":
			if m := rePhpNS.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "namespace", Name: m[1], StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			} else if m := rePhpType.FindStringSubmatch(line); m != nil {
				kind, name := m[1], m[2]
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := rePhpFunc.FindStringSubmatch(line); m != nil {
				name := m[1]
				kind := "func"
				if len(scopes) > 0 {
					kind = "method"
					name = qualify(name)
				}
				out = append(out, OutlineSymbol{Kind: kind, Name: name + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			}

		default: // TypeScript / JavaScript (.ts, .tsx, .js, .jsx, .mjs, .cjs)
			if m := reTSClass.FindStringSubmatch(line); m != nil {
				kind, name := m[1], m[2]
				end := findBraceEnd(lines, i, cm, ext)
				out = append(out, OutlineSymbol{Kind: kind, Name: name, StartLine: i, EndLine: end})
				if end > i && (kind == "class" || kind == "interface" || kind == "namespace") {
					scopes = append(scopes, scopeFrame{name: name, endRow: end})
				}
			} else if m := reTSFunc.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "func", Name: m[1] + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			} else if m := reTSArrow.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "func", Name: m[1] + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			} else if m := reTSFnExpr.FindStringSubmatch(line); m != nil {
				out = append(out, OutlineSymbol{Kind: "func", Name: m[1] + "()", StartLine: i, EndLine: findBraceEnd(lines, i, cm, ext)})
			} else if len(scopes) > 0 {
				if m := reTSMethod.FindStringSubmatch(line); m != nil && !controlKeywords[m[1]] {
					out = append(out, OutlineSymbol{
						Kind:      "method",
						Name:      qualify(m[1]) + "()",
						StartLine: i,
						EndLine:   findBraceEnd(lines, i, cm, ext),
					})
				}
			}
		}
	}
	return out
}
