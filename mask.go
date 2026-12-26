package main

import (
	"path"
	"regexp"
	"strings"
)

const (
	masked = "[hidden]"
	// secretName matches a setting whose value should not be shown.
	secretName = `[\w.-]*(?:password|passwd|passphrase|pwd|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|preshared[_-]?key|credential)[\w.-]*`
)

// Masking is a safety net, not a guarantee: it knows common secret shapes only.
var (
	pemBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----[\s\S]*?(?:-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----|\z)`)
	// Bare key material, for a diff hunk that starts inside a key.
	base64Line = regexp.MustCompile(`(?m)^([+\- ]?)[A-Za-z0-9+/]{60,76}={0,2}$`)
	knownToken = regexp.MustCompile(`\b(?:` + strings.Join([]string{
		`sk-[A-Za-z0-9_-]{16,}`,
		`gh[opsur]_[A-Za-z0-9]{20,}`,
		`github_pat_[A-Za-z0-9_]{20,}`,
		`glpat-[A-Za-z0-9_-]{16,}`,
		`xox[abeprs]-[A-Za-z0-9-]{10,}`,
		`A(?:KIA|SIA)[A-Z0-9]{16}`,
		`AIza[A-Za-z0-9_-]{30,}`,
		`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)?`,
		`SG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}`,
		`(?:npm|hf|whsec|dop_v1|pk)_[A-Za-z0-9]{24,}`,
		`(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{10,}`,
		`(?:live|test)_[A-Za-z0-9]{28,}`,
		`c[ks]_[a-f0-9]{32,}`,
	}, "|") + `)`)
	authHeader = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{8,}`)
	urlLogin   = regexp.MustCompile(`(://[^\s/:@"']*:)[^\s/@"']+(@)`)
	secretFlag = regexp.MustCompile(`(?i)((?:^|[\s"'])--?[\w-]*(?:password|passwd|secret|token|api-?key)[\s=]+)("[^"\n]*"?|'[^'\n]*'?|[^\s"']+)`)
	// name = "value", "name": "value", also with escaped quotes.
	quotedValue = regexp.MustCompile(`(?i)(` + secretName + `\\*["']?\s*(?:=>|:=|[:=])\s*\\*)("[^"\n]{4,}"?|'[^'\n]{4,}'?)`)
	// NAME=value as in shells and env files.
	envValue = regexp.MustCompile(`(?i)(` + secretName + `=)([^\s"'$=&;,(){}<>\[\]][^\s"'&;]{3,})`)
	// name = value at the end of a line, as in INI and WireGuard files.
	iniValue = regexp.MustCompile(`(?im)(` + secretName + `[ \t]+=[ \t]*)([^\s"'$=&;,(){}<>\[\]][^\s"'&;,(){}<>\[\]]{3,})[ \t]*$`)
	// name: value alone on a line, as in YAML and HTTP headers. The line may
	// start with a file name and line number, as printed by Read and grep.
	yamlValue = regexp.MustCompile(`(?im)^([+\- ]?\s*(?:[^\s:]+[:-])?(?:\d+[:\t→-])?[\s-]*` + secretName + `:[ \t]+)([^\s"'${}\[\]|>&*(][^\s,;(){}]{3,})[ \t]*$`)
)

// Mask replaces text that looks like a secret.
func Mask(s string) string {
	if len(s) < 8 {
		return s
	}
	s = pemBlock.ReplaceAllString(s, masked)
	s = base64Line.ReplaceAllString(s, "${1}"+masked)
	s = knownToken.ReplaceAllString(s, masked)
	s = authHeader.ReplaceAllString(s, "${1}${2}"+masked)
	s = urlLogin.ReplaceAllString(s, "${1}"+masked+"${2}")
	s = secretFlag.ReplaceAllString(s, "${1}"+masked)
	s = quotedValue.ReplaceAllString(s, "${1}\""+masked+"\"")
	s = envValue.ReplaceAllString(s, "${1}"+masked)
	s = iniValue.ReplaceAllString(s, "${1}"+masked)
	return yamlValue.ReplaceAllString(s, "${1}"+masked)
}

// MaskCut masks s and limits its size. Cutting through a secret could leave a
// piece no pattern matches, so the text around the cut is dropped as well.
func MaskCut(s string, limit int) (string, bool) {
	const margin = 4096
	cut := len(s) > limit+margin
	if cut {
		s = s[:limit+margin]
	}
	s = Mask(s)
	if cut {
		s = s[:max(0, len(s)-margin)]
	}
	if len(s) > limit {
		s, cut = s[:limit], true
	}
	return strings.ToValidUTF8(s, ""), cut
}

var secretNames = map[string]bool{
	".npmrc": true, ".netrc": true, ".pgpass": true, ".git-credentials": true,
	".htpasswd": true, ".dev.vars": true, "credentials": true,
}

// SecretFile reports whether a file name usually holds secrets.
func SecretFile(name string) bool {
	b := strings.ToLower(path.Base(name))
	for _, s := range []string{".example", ".sample", ".template", ".dist"} {
		if strings.HasSuffix(b, s) {
			return false
		}
	}
	if secretNames[b] || b == ".env" || strings.HasPrefix(b, ".env.") || strings.HasPrefix(b, ".dev.vars.") {
		return true
	}
	for _, s := range []string{".env", ".pem", ".key", ".p12", ".pfx", ".kdbx", ".tfvars", ".tfstate", ".jks", ".ppk"} {
		// A bare ".key" is a field in a jq filter, "process.env" is code.
		if len(b) > len(s) && strings.HasSuffix(b, s) && b != "process.env" && b != "meta.env" && b != "import.meta.env" {
			return true
		}
	}
	for _, s := range []string{"id_rsa", "id_ed25519", "id_ecdsa"} {
		if b == s {
			return true
		}
	}
	if tokenFile(b) || (strings.HasPrefix(b, "wg") && strings.HasSuffix(b, ".conf")) {
		return true
	}
	if strings.Contains(b, "secret") || strings.Contains(b, "credential") || strings.Contains(b, "service-account") {
		switch path.Ext(b) {
		case ".json", ".yml", ".yaml", ".toml", ".ini", ".txt":
			return true
		}
	}
	return false
}

// tokenFile matches names like .cf_api_token, but not token.go.
func tokenFile(base string) bool {
	return strings.Contains(base, "token") && !strings.Contains(strings.TrimPrefix(base, "."), ".")
}

// MentionsSecretFile reports whether a shell command names such a file.
func MentionsSecretFile(command string) bool {
	for _, w := range strings.FieldsFunc(command, func(r rune) bool {
		return strings.ContainsRune(" \t\n\"'`;|&<>()=,:@", r)
	}) {
		// "grep token main.go" searches for a word; "~/.api_token" is a file.
		if tokenFile(strings.ToLower(path.Base(w))) && !strings.Contains(w, "/") && !strings.HasPrefix(w, ".") {
			continue
		}
		if SecretFile(w) {
			return true
		}
	}
	return false
}
