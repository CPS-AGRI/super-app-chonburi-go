package mail

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

type mockRoundTripper func(req *http.Request) (*http.Response, error)

func (m mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m(req)
}

func TestRelayEmailSenderHMACHeaders(t *testing.T) {
	secret := "c1cb26afd0acfc5568fc8d2e8c534e2b66a071a0a407119aae1ff0317592edee"

	sender := &relayEmailSender{
		relayURL:    "http://10.1.2.25:50060/api/v1/mail/send",
		relaySecret: secret,
		httpClient: &http.Client{
			Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
				ts := r.Header.Get("X-Timestamp")
				nonce := r.Header.Get("X-Nonce")
				sig := r.Header.Get("X-Signature")
				m2m := r.Header.Get("X-M2M-Key")

				if ts == "" || nonce == "" || sig == "" {
					t.Errorf("Missing HMAC headers: ts=%s, nonce=%s, sig=%s", ts, nonce, sig)
				}
				if m2m != secret {
					t.Errorf("Expected X-M2M-Key=%s, got %s", secret, m2m)
				}

				body, _ := io.ReadAll(r.Body)
				expectedSig := computeRelayHMAC(secret, http.MethodPost, r.URL.Path, ts, nonce, body)
				if sig != expectedSig {
					t.Errorf("Signature mismatch: expected %s, got %s", expectedSig, sig)
				}

				var payload map[string]any
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Errorf("Failed to parse body: %v", err)
				}

				respBody := io.NopCloser(bytes.NewReader([]byte(`{"success":true}`)))
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       respBody,
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	err := sender.SendHTML([]string{"test@example.com"}, "Subject Test", "<p>Hello</p>")
	if err != nil {
		t.Fatalf("SendHTML returned error: %v", err)
	}
}
