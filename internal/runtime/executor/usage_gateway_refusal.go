package executor

import (
	"errors"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// isGatewayRefusal reports whether err is the gateway refusing a request over
// its content before anything was sent upstream.
func isGatewayRefusal(err error) bool {
	refusal, ok := errors.AsType[cliproxyexecutor.UnsupportedContentError](err)
	return ok && refusal != nil && refusal.IsUnsupportedContent()
}

// detachAccountIfGatewayRefused files a request the gateway refused itself under
// no account and no channel, as loop protection files one it answers (see
// ToolLoopAnswered). The scheduler had picked an account by then, but the
// account was never asked, and counting the failure against it would lower its
// success rate and the channel's. The route trace still names it.
func (r *usageReporter) detachAccountIfGatewayRefused(err error) {
	if !isGatewayRefusal(err) {
		return
	}
	r.authID, r.authIndex, r.authSubjectID = "", "", ""
	r.channelName, r.source = "", ""
}
