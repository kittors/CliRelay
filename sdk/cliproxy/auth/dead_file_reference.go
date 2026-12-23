package auth

import (
	"net/http"
	"regexp"
	"strings"
)

// Dead file references.
//
// A request can name a file by the id an upstream gave it at upload instead of
// carrying the bytes. The id works only for the account that uploaded the file,
// and only until it expires. Each upstream refuses one it cannot resolve in its
// own way: Codex with a 400, Claude with a 404, Gemini with a 403. The account
// did nothing wrong, and the relay cannot tell which account, if any, holds the
// file, so the failure is the request's own: it is not failed over, and no
// account cools down for it. Read as an account failure, a single such request
// held its model back on every account that could serve it (10 minutes for the
// 404, 30 for the 403), and repeated 400s paused the accounts one after another,
// so everyone else's requests failed too.

// The refusals are matched by their wording and only under the status they come
// with. The same statuses also carry real account failures (a model the plan
// leaves out, a permission the account lacks, a wrong base URL answering "File
// not found."), and those must keep cooling the account down.
var (
	// Claude: "File `file_011CNha8iCJcU1wXNR6q4V8w` not found."
	// OpenAI: "Files [file_abc123] were not found"
	missingFilePattern = regexp.MustCompile("(?i)\\bfile `[^`]+` not found|\\bfile not found: file[_-]|\\bfiles? \\[[^\\]]+\\] (?:was|were) not found")
	// Gemini: "You do not have permission to access the File abc123 or it may
	// not exist."
	unreadableFilePattern = regexp.MustCompile(`(?i)permission to access the file \S+ or it may not exist`)
)

// IsDeadFileReference reports whether an upstream HTTP status and error message
// mean a file referenced by the request does not exist or is not readable by
// the account.
func IsDeadFileReference(status int, message string) bool {
	switch status {
	case http.StatusBadRequest:
		// Codex, as its backend answered on 2026-12-22:
		// "Failed to download file. File URL is invalid."
		return strings.Contains(strings.ToLower(message), "failed to download file") || missingFilePattern.MatchString(message)
	case http.StatusNotFound:
		return missingFilePattern.MatchString(message)
	case http.StatusForbidden:
		return unreadableFilePattern.MatchString(message)
	default:
		return false
	}
}

// isDeadFileReferenceError reports whether err is an upstream saying that a file
// the request names does not exist or is not the account's to read.
func isDeadFileReferenceError(err error) bool {
	if err == nil {
		return false
	}
	return IsDeadFileReference(statusCodeFromError(err), err.Error())
}
