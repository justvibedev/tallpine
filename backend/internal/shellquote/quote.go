// Package shellquote is the backend's one POSIX shell quoting rule.
package shellquote

import "strings"

// Single quotes s as one POSIX shell word: wrapped in single quotes, with each
// embedded single quote ending the quoted run, added as a backslash-escaped
// quote, and the run reopened. git's sq_dequote reads the same form, so the
// result is also safe in GIT_CONFIG_PARAMETERS.
// It is not for PowerShell, cmd.exe or YAML, which quote differently.
func Single(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
