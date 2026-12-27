package book

import (
	"path"
	"strings"
)

type listingComment struct{ open, close string }

func (c listingComment) wrap(text string) string {
	if c.close == "" {
		return c.open + " " + text
	}
	return c.open + " " + c.escape(text) + " " + c.close
}

func (c listingComment) escape(text string) string {
	if c.close == "" {
		return text
	}
	// Keep filenames containing the closing delimiter inside the comment.
	return strings.ReplaceAll(text, c.close, strings.Join(strings.Split(c.close, ""), " "))
}

func commentForFile(name string) listingComment {
	base := path.Base(name)
	switch base {
	case "Jenkinsfile":
		return listingComment{"//", ""}
	case "CMakeLists.txt", "Makefile", "GNUmakefile", "Dockerfile", "Containerfile", "Gemfile", "Rakefile":
		return listingComment{"#", ""}
	}
	switch path.Ext(base) {
	case ".R", ".S", ".s":
		return listingComment{"#", ""}
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".c", ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx", ".m", ".mm", ".cs", ".java", ".go", ".rs", ".swift", ".kt", ".kts", ".scala", ".groovy", ".gradle", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".dart", ".php", ".zig", ".v", ".sv", ".svh", ".wgsl", ".glsl", ".hlsl", ".proto", ".sol", ".jsonc", ".json5", ".cue", ".fs", ".fsi", ".fsx", ".bicep", ".pug":
		return listingComment{"//", ""}
	case ".css", ".less", ".scss":
		return listingComment{"/*", "*/"}
	case ".html", ".htm", ".xml", ".xhtml", ".svg", ".md", ".markdown", ".xsl", ".xslt", ".xsd", ".pom", ".plist", ".vue", ".svelte", ".csproj", ".fsproj":
		return listingComment{"<!--", "-->"}
	case ".ml", ".mli", ".re", ".rei", ".sml", ".sig", ".nb", ".wl", ".pas", ".pp":
		return listingComment{"(*", "*)"}
	case ".sql", ".lua", ".hs", ".elm", ".vhd", ".vhdl", ".ada", ".adb", ".ads", ".agda", ".lean", ".purs":
		return listingComment{"--", ""}
	case ".eex", ".heex":
		return listingComment{"<%!--", "--%>"}
	case ".wat":
		return listingComment{";;", ""}
	case ".lisp", ".lsp", ".el", ".cl", ".scm", ".ss", ".rkt", ".clj", ".cljs", ".cljc", ".edn", ".asm", ".ini", ".desktop", ".ahk":
		return listingComment{";", ""}
	case ".tex", ".sty", ".cls", ".bib", ".erl", ".hrl", ".plg", ".pro", ".mzn", ".dzn":
		return listingComment{"%", ""}
	case ".f", ".for", ".f77", ".f90", ".f95", ".f03", ".f08", ".f18":
		return listingComment{"!", ""}
	case ".bas", ".vb", ".vbs":
		return listingComment{"'", ""}
	case ".bat", ".cmd":
		return listingComment{"REM", ""}
	case ".vim":
		return listingComment{`"`, ""}
	case ".rst":
		return listingComment{"..", ""}
	default:
		return listingComment{"#", ""}
	}
}
