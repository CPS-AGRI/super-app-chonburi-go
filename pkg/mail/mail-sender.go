package mail

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

type EmailSender interface {
	SendHTML(to []string, subject, body string) error
}

type smtpEmailSender struct {
	host     string
	port     string
	email    string
	password string
}

type relayEmailSender struct {
	relayURL    string
	relaySecret string
	httpClient  *http.Client
}

func NewSMTPEmailSender(host, port, email, password string) EmailSender {
	return &smtpEmailSender{
		host:     host,
		port:     port,
		email:    email,
		password: password,
	}
}

func NewRelayEmailSender(relayURL, relaySecret string) EmailSender {
	return &relayEmailSender{
		relayURL:    strings.TrimSpace(relayURL),
		relaySecret: strings.TrimSpace(relaySecret),
		httpClient:  &http.Client{Timeout: 15 * time.Second},
	}
}

func NewEmailSender(relayURL, relaySecret, host, port, email, password string) EmailSender {
	if strings.TrimSpace(relayURL) != "" {
		return NewRelayEmailSender(relayURL, relaySecret)
	}
	return NewSMTPEmailSender(host, port, email, password)
}

func (s *smtpEmailSender) SendHTML(to []string, subject, body string) error {
	if s.host == "" || s.port == "" || s.email == "" {
		return fmt.Errorf("SMTP configuration is incomplete (host=%s, port=%s, email=%s)", s.host, s.port, s.email)
	}

	header := make(map[string]string)
	header["From"] = s.email
	header["To"] = strings.Join(to, ",")
	header["Subject"] = subject
	header["MIME-Version"] = "1.0"
	header["Content-Type"] = "text/html; charset=\"UTF-8\""

	message := ""
	for k, v := range header {
		message += fmt.Sprintf("%s: %s\r\n", k, v)
	}
	message += "\r\n" + body

	cleanPass := strings.ReplaceAll(s.password, " ", "")
	auth := smtp.PlainAuth("", s.email, cleanPass, s.host)
	addr := fmt.Sprintf("%s:%s", s.host, s.port)

	err := smtp.SendMail(addr, auth, s.email, to, []byte(message))
	if err != nil {
		return fmt.Errorf("failed to send email via SMTP: %w", err)
	}

	return nil
}

func (r *relayEmailSender) SendHTML(to []string, subject, body string) error {
	if r.relayURL == "" {
		return errors.New("mail relay URL is not configured")
	}

	payload, err := json.Marshal(map[string]any{
		"to":      to,
		"subject": subject,
		"body":    body,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal mail relay payload: %w", err)
	}

	req, err := http.NewRequest("POST", r.relayURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create mail relay request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	if r.relaySecret != "" {
		nonceBytes := make([]byte, 16)
		if _, err := rand.Read(nonceBytes); err == nil {
			nonce := hex.EncodeToString(nonceBytes)
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			sig := computeRelayHMAC(r.relaySecret, http.MethodPost, req.URL.Path, ts, nonce, payload)

			req.Header.Set("X-Timestamp", ts)
			req.Header.Set("X-Nonce", nonce)
			req.Header.Set("X-Signature", sig)
		}
		req.Header.Set("X-M2M-Key", r.relaySecret)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to connect to mail relay (%s): %w", r.relayURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("mail relay returned error (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	return nil
}

func computeRelayHMAC(secret, method, path, timestamp, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	canonical := strings.Join([]string{
		strings.ToUpper(method),
		path,
		timestamp,
		nonce,
		hex.EncodeToString(bodySum[:]),
	}, "\n")

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}
