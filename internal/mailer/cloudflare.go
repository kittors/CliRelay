package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const cloudflareAPIBase = "https://api.cloudflare.com/client/v4"

// cloudflareReplyLimit bounds what is read of an answer.
const cloudflareReplyLimit = 64 << 10

// sendCloudflare posts to Cloudflare Email Service, which works where outbound
// SMTP ports are closed.
// https://developers.cloudflare.com/email-service/api/send-emails/rest-api/
func (s *Sender) sendCloudflare(ctx context.Context, settings Settings, msg Message) error {
	from := map[string]string{"address": settings.FromAddress}
	if settings.FromName != "" {
		from["name"] = settings.FromName
	}
	payload := map[string]any{"to": msg.To, "from": from, "subject": msg.Subject, "text": msg.Text}
	if msg.HTML != "" {
		payload["html"] = msg.HTML
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	base := s.cloudflareBase
	if base == "" {
		base = cloudflareAPIBase
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/accounts/"+settings.CloudflareAccountID+"/email/sending/send", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+settings.CloudflareAPIToken)
	request.Header.Set("Content-Type", "application/json")
	client := s.httpClient
	if client == nil {
		client = &http.Client{Timeout: s.timeout()}
	}
	response, err := client.Do(request)
	if err != nil {
		return &SendError{Reason: ReasonConnect, Detail: err.Error(), Err: err}
	}
	defer func() { _ = response.Body.Close() }()
	reply, err := io.ReadAll(io.LimitReader(response.Body, cloudflareReplyLimit))
	if err != nil {
		return &SendError{Reason: ReasonConnect, Detail: err.Error(), Err: err}
	}
	return cloudflareResult(response.StatusCode, reply)
}

func cloudflareResult(status int, reply []byte) error {
	var parsed struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
		Result struct {
			PermanentBounces []string `json:"permanent_bounces"`
		} `json:"result"`
	}
	if err := json.Unmarshal(reply, &parsed); err != nil {
		return &SendError{Reason: ReasonUnexpectedFailure, Detail: fmt.Sprintf("HTTP %d", status), Err: errors.New("the answer is not JSON")}
	}
	if status < 300 && parsed.Success {
		// Accepted as a request, and refused as a delivery in the same answer.
		if len(parsed.Result.PermanentBounces) > 0 {
			return &SendError{Reason: ReasonRecipient, Detail: "permanent bounce"}
		}
		return nil
	}
	reason := ReasonRejected
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		reason = ReasonAuth
	case status == http.StatusTooManyRequests:
		reason = ReasonRateLimited
	case status >= 500:
		reason = ReasonTemporary
	}
	details := make([]string, 0, len(parsed.Errors))
	for i, item := range parsed.Errors {
		if i == 0 {
			reason = cloudflareReason(item.Code, reason)
		}
		details = append(details, fmt.Sprintf("%d %s", item.Code, item.Message))
	}
	if len(details) == 0 {
		details = append(details, fmt.Sprintf("HTTP %d", status))
	}
	return &SendError{Reason: reason, Detail: strings.Join(details, "; ")}
}

// cloudflareReason maps the documented error codes worth telling apart.
func cloudflareReason(code int, fallback string) string {
	switch code {
	case 10000, 10101, 10102, 10103, 10105:
		return ReasonAuth
	case 10203, 10204, 10207:
		return ReasonSender
	case 10205:
		return ReasonRecipient
	case 10208:
		// The free plan only writes to addresses verified in the account.
		return ReasonRecipientPlan
	case 10004:
		return ReasonRateLimited
	case 10206:
		// The sending domain was added a moment ago and is still being set up.
		return ReasonTemporary
	default:
		return fallback
	}
}
