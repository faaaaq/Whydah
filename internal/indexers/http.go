package indexers

import (
	"context"
	"errors"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/httpclient"
)

func mapHTTPError(err error) error {
	if err == nil {
		return nil
	}
	var httpErr *httpclient.Error
	if errors.As(err, &httpErr) {
		var details any
		if httpErr.URL != "" {
			details = map[string]any{"url": httpErr.URL}
		}
		return apierr.New(httpErr.Code, httpErr.Message, httpErr.Status, details)
	}
	return err
}

func requestText(ctx context.Context, rawURL string, timeout time.Duration, headers map[string]string, retries *int) (string, error) {
	res, err := httpclient.Request(ctx, rawURL, httpclient.Options{
		Expect: "text", Timeout: timeout, Headers: headers, Retries: retries,
	})
	if err != nil {
		return "", mapHTTPError(err)
	}
	return res.Text, nil
}

func requestBuffer(ctx context.Context, rawURL string, timeout time.Duration, headers map[string]string) ([]byte, error) {
	res, err := httpclient.Request(ctx, rawURL, httpclient.Options{Expect: "buffer", Timeout: timeout, Headers: headers})
	if err != nil {
		return nil, mapHTTPError(err)
	}
	return res.Buffer, nil
}
