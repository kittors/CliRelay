package executor

import (
	"fmt"
	"net/http"
	"time"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// xaiSlowUploadAfter is how long a request has to have been under way before a
// 401 is read as "the body took too long". cli-chat-proxy answers an upload that
// drags on with 401 {"error":"Authentication required"}. Over the four days
// before 2026-12-30 it did so 369 times, never sooner than 66 seconds and only
// to bodies over 1 MB behind a slow egress proxy, while the same token kept
// working for every other request.
var xaiSlowUploadAfter = 60 * time.Second

// newXAIResponsesErr is newXAIStatusErr for a /responses request that waited
// this long for its answer. It keeps an upload that was too slow from being
// taken for a dead token. That mistake refreshed the token within seconds, over
// a hundred times in three days where the CLI refreshes every six hours, held
// the account back from everyone else and uploaded the same body twice more.
//
// A token that is past its expiry, or whose expiry is unknown, is still a 401:
// the ordinary refresh is right for it. So is one xAI has revoked early, which
// every quicker request on the account reports without this delay.
func newXAIResponsesErr(auth *cliproxyauth.Auth, statusCode int, body []byte, header http.Header, waited time.Duration, sent int) statusErr {
	if statusCode == http.StatusUnauthorized && waited >= xaiSlowUploadAfter {
		if expires, ok := auth.ExpirationTime(); ok && time.Now().Before(expires) {
			return statusErr{
				code: http.StatusGatewayTimeout,
				msg: fmt.Sprintf(`{"error":{"message":"Grok stopped waiting for this request: %.1f MB took %d seconds to upload. Try again with a shorter conversation or fewer images.","type":"upstream_error","code":"upload_too_slow"}}`,
					float64(sent)/1e6, int(waited.Seconds())),
				// Not the account's fault, and another try would upload it all again.
				requestFault: true,
				upstreamBody: append([]byte(nil), body...),
				headers:      header.Clone(),
			}
		}
	}
	return newXAIStatusErr(statusCode, body, header)
}
