package providers

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/errclassify"
)

func validateOptionalBaseURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if err := errclassify.ValidateHTTPURL(trimmed, "base-url", "供应商接口地址（base-url）"); err != nil {
		return err
	}
	return nil
}

func validateOptionalProxyURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if err := errclassify.ValidateProxyURL(trimmed); err != nil {
		err.Field = "proxy-url"
		return err
	}
	return nil
}
