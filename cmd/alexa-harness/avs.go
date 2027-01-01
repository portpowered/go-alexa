package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/http2"
)

const (
	avsEventPath             = "/v20160207/events"
	avsDirectivesPath        = "/v20160207/directives"
	avsEventRequestTimeout   = 20 * time.Second
	avsDirectiveMaxLineBytes = 8 << 20
	avsErrorBodyMaxBytes     = 512
)

type avsHeader struct {
	Namespace             string `json:"namespace"`
	Name                  string `json:"name"`
	MessageID             string `json:"messageId"`
	PayloadVersion        string `json:"payloadVersion,omitempty"`
	CorrelationToken      string `json:"correlationToken,omitempty"`
	EventCorrelationToken string `json:"eventCorrelationToken,omitempty"`
}

type avsDirective struct {
	Header  avsHeader       `json:"header"`
	Payload json.RawMessage `json:"payload"`
}

type avsEventClient struct {
	authority  string
	token      string
	httpClient *http.Client
	transport  *http2.Transport
	directives chan avsDirective
	errs       chan error
	closeMu    sync.Mutex
	closed     bool
	stop       context.CancelFunc
	body       io.Closer
}

func eventAuthorityForRegion(region string) string {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "eu":
		return "alexa.eu.gateway.devices.a2z.com"
	case "jp":
		return "alexa.fe.gateway.devices.a2z.com"
	default:
		return "alexa.na.gateway.devices.a2z.com"
	}
}

func newAVSEventClient(token string, authority string) *avsEventClient {
	transport := &http2.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
		AllowHTTP: false,
	}

	return &avsEventClient{
		authority:  authority,
		token:      token,
		transport:  transport,
		httpClient: &http.Client{Transport: transport},
		directives: make(chan avsDirective, 64),
		errs:       make(chan error, 1),
	}
}

// Open starts the long-lived HTTP/2 downchannel that delivers asynchronous
// directives. Directives returned synchronously by POST /events are parsed by
// SendEvent and delivered separately.
func (c *avsEventClient) Open(ctx context.Context) error {
	streamCtx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, "https://"+c.authority+avsDirectivesPath, nil)
	if err != nil {
		cancel()
		return fmt.Errorf("create directive stream request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "*/*")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		cancel()
		return fmt.Errorf("open directive stream: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, avsErrorBodyMaxBytes))
		_ = resp.Body.Close()
		cancel()
		return fmt.Errorf("open directive stream returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	c.stop = cancel
	c.body = resp.Body

	go c.readDirectiveStream(streamCtx, resp.Body)

	return nil
}

func (c *avsEventClient) readDirectiveStream(ctx context.Context, body io.Reader) {
	defer func() { _ = body.(io.Closer).Close() }()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), avsDirectiveMaxLineBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}

		for _, directive := range parseAVSDirectives([]byte(line)) {
			select {
			case c.directives <- directive:
			case <-ctx.Done():
				return
			}
		}
	}

	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		select {
		case c.errs <- err:
		default:
		}
	}
}

func parseAVSDirectives(body []byte) []avsDirective {
	var directives []avsDirective

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 0, 64*1024), avsDirectiveMaxLineBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}

		var envelope struct {
			Directive *avsDirective `json:"directive"`
		}

		if err := json.Unmarshal([]byte(line), &envelope); err == nil &&
			envelope.Directive != nil && envelope.Directive.Header.Name != "" {
			directives = append(directives, *envelope.Directive)
		}
	}

	return directives
}

// SendEvent posts an AVS event and returns directives carried in the POST
// response. It is the caller's job to enqueue those directives for handling.
func (c *avsEventClient) SendEvent(
	ctx context.Context,
	namespace string,
	name string,
	payloadVersion string,
	correlationToken string,
	payload any,
) ([]avsDirective, int, error) {
	metadata := map[string]any{
		"event": map[string]any{
			"header": avsHeader{
				Namespace:        namespace,
				Name:             name,
				MessageID:        uuid.NewString(),
				PayloadVersion:   payloadVersion,
				CorrelationToken: correlationToken,
			},
			"payload": payload,
		},
	}

	metadataJSON, err := json.Marshal(metadata)
	if err != nil {
		return nil, 0, fmt.Errorf("encode event metadata: %w", err)
	}

	var body bytes.Buffer

	writer := multipart.NewWriter(&body)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", `form-data; name="metadata"`)
	header.Set("Content-Type", "application/json")
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, 0, fmt.Errorf("create metadata part: %w", err)
	}

	if _, err := part.Write(metadataJSON); err != nil {
		return nil, 0, fmt.Errorf("write metadata part: %w", err)
	}

	if err := writer.Close(); err != nil {
		return nil, 0, fmt.Errorf("close event multipart body: %w", err)
	}

	postCtx, cancel := context.WithTimeout(ctx, avsEventRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, "https://"+c.authority+avsEventPath, bytes.NewReader(body.Bytes()))
	if err != nil {
		return nil, 0, fmt.Errorf("create event request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "*/*")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("post %s/%s event: %w", namespace, name, err)
	}
	defer func() { _ = resp.Body.Close() }()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read event response: %w", err)
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		truncated := strings.TrimSpace(string(responseBody))
		if len(truncated) > avsErrorBodyMaxBytes {
			truncated = truncated[:avsErrorBodyMaxBytes]
		}

		return nil, resp.StatusCode, fmt.Errorf("post %s/%s event returned HTTP %d: %s", namespace, name, resp.StatusCode, truncated)
	}

	return parseAVSDirectives(responseBody), resp.StatusCode, nil
}

func (c *avsEventClient) enqueue(ctx context.Context, directives []avsDirective) {
	for _, directive := range directives {
		select {
		case c.directives <- directive:
		case <-ctx.Done():
			return
		}
	}
}

func (c *avsEventClient) Close() {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return
	}
	c.closed = true
	c.closeMu.Unlock()

	if c.stop != nil {
		c.stop()
	}

	if c.body != nil {
		_ = c.body.Close()
	}

	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}
