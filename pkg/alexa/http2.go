package alexa

// Package connection provides HTTP/2 bidirectional communication for receiving real-time events from Alexa.
// It manages connection lifecycle, reconnection, and event streaming.
import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"time"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
	"github.com/portpowered/go-alexa/pkg/internal/apiroutes"
	"golang.org/x/net/http2"
)

const (
	eventMessageBufferSize   = 100
	eventErrorBufferSize     = 10
	connectionWorkerCount    = 2
	keepaliveInterval        = 299 * time.Second
	eventSendTimeout         = 20 * time.Second
	eventErrorBodyMaxBytes   = 512
	directiveBufferSize      = 64
	avsDirectiveMaxLineBytes = 8 << 20

	// A connection that stays silent for eventReadIdleTimeout is probed with an HTTP/2
	// PING frame, and fails when no answer arrives within eventPingTimeout.
	eventReadIdleTimeout = 60 * time.Second
	eventPingTimeout     = 15 * time.Second
	// Each connection has its own transport, so nothing reuses its socket once the
	// stream ends. Without a limit, the PING probe would keep that socket open forever.
	eventIdleConnTimeout = 2 * time.Second

	// Skipped reports at most skippedKindLimit kinds, and the rest as skippedKindOther.
	// skippedKindUnreadable is input whose kind could not be read either.
	skippedKindLimit      = 32
	skippedKindOther      = "other"
	skippedKindUnreadable = "unreadable"
)

// HTTP2Connection implements the alexa.Connection interface for HTTP/2 event streaming.
type HTTP2Connection struct {
	authority   string
	bearerToken string
	tokenGetter func(ctx context.Context) (string, error)
	client      *http.Client
	transport   *http2.Transport
	//nolint:containedctx // Background stream goroutines observe connection closure through this context.
	ctx            context.Context
	cancel         context.CancelFunc
	requestCancel  context.CancelFunc
	stopCloseHook  func() bool
	stopParentHook func() bool
	wg             sync.WaitGroup
	mu             sync.RWMutex
	response       *http.Response
	responseReader *bufio.Reader
	messageChan    chan *alexaapimodels.Event
	errChan        chan error
	pendingErr     error
	boundary       string
	closed         bool
	channelsClosed bool
	lastPing       time.Time
	owner          *Session
	directiveChan  chan *alexaapimodels.Directive
	skipped        map[string]int
}

// HTTP2ConnectionOption is a function that configures an HTTP2Connection.
type HTTP2ConnectionOption func(*HTTP2Connection)

// WithTokenGetter sets a function to retrieve tokens dynamically.
func WithTokenGetter(getter func(ctx context.Context) (string, error)) HTTP2ConnectionOption {
	return func(c *HTTP2Connection) {
		c.tokenGetter = getter
	}
}

// WithAuthority sets the HTTP/2 authority (hostname) for the connection.
func WithAuthority(authority string) HTTP2ConnectionOption {
	return func(c *HTTP2Connection) {
		c.authority = authority
	}
}

// http2Connection creates a new HTTP/2 connection for event streaming.
func http2Connection(opts ...HTTP2ConnectionOption) *HTTP2Connection {
	ctx, cancel := context.WithCancel(context.Background())

	transport := &http2.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: false,
			MinVersion:         tls.VersionTLS12,
		},
		AllowHTTP:       false,
		ReadIdleTimeout: eventReadIdleTimeout,
		PingTimeout:     eventPingTimeout,
		IdleConnTimeout: eventIdleConnTimeout,
	}

	conn := &HTTP2Connection{
		authority:      alexaapimodels.Http2ConnectionUriNa, // Default to NA
		bearerToken:    "",
		tokenGetter:    nil,
		transport:      transport,
		ctx:            ctx,
		cancel:         cancel,
		requestCancel:  nil,
		stopCloseHook:  nil,
		stopParentHook: nil,
		wg:             sync.WaitGroup{},
		mu:             sync.RWMutex{},
		response:       nil,
		responseReader: nil,
		messageChan:    make(chan *alexaapimodels.Event, eventMessageBufferSize),
		errChan:        make(chan error, eventErrorBufferSize),
		boundary:       "",
		closed:         false,
		channelsClosed: false,
		lastPing:       time.Time{},
		client: &http.Client{
			Transport: transport,
			Timeout:   0, // No timeout for long-lived connections
		},
	}

	for _, opt := range opts {
		opt(conn)
	}

	return conn
}

// newSessionHTTP2Connection creates an account-owned event stream and uses an
// injected HTTP client when the caller configured one.
func newSessionHTTP2Connection(
	authority string,
	tokenGetter func(context.Context) (string, error),
	client *http.Client,
) *HTTP2Connection {
	connection := http2Connection(WithAuthority(authority), WithTokenGetter(tokenGetter))
	if client != nil {
		connection.client = client
		connection.transport = nil
	}

	return connection
}

// Connect establishes the HTTP/2 connection to the directives endpoint.
func (c *HTTP2Connection) Connect(ctx context.Context) error {
	c.mu.Lock()

	if c.closed {
		c.mu.Unlock()

		return alexaapimodels.NewClosedError("cannot connect: connection is already closed")
	}

	requestCtx, requestCancel := context.WithCancel(ctx)
	//nolint:contextcheck // Merge the connection lifetime into this caller-scoped request.
	stopCloseHook := context.AfterFunc(c.ctx, requestCancel)
	stopParentHook := context.AfterFunc(requestCtx, c.cancel)
	c.requestCancel = requestCancel
	c.stopCloseHook = stopCloseHook
	c.stopParentHook = stopParentHook
	c.mu.Unlock()

	token, err := c.getToken(requestCtx)
	if err != nil {
		return err
	}

	// Build the URL for the directives endpoint
	url := fmt.Sprintf("https://%s%s", c.authority, apiroutes.ChannelDirectivesAddress)

	// Create a request for the HTTP/2 connection
	req, err := http.NewRequestWithContext(requestCtx, apiroutes.MethodOpenDirectiveStream, url, nil)
	if err != nil {
		return alexaapimodels.NewConnectionError("failed to create request", err)
	}

	req.Header.Set(apiroutes.HeaderAuthorization, "Bearer "+token)
	req.Header.Set(apiroutes.HeaderAccept, "*/*")

	// Perform the request
	resp, err := c.client.Do(req)
	if err != nil {
		return alexaapimodels.NewNetworkError("failed to connect to server", err)
	}

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		return alexaapimodels.NewAuthenticationError(string(body), resp.StatusCode)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		return alexaapimodels.NewHTTPError(resp, string(body))
	}

	c.mu.Lock()

	if c.closed {
		c.mu.Unlock()

		_ = resp.Body.Close()

		return alexaapimodels.NewClosedError("connection closed while connecting")
	}

	c.response = resp
	c.responseReader = bufio.NewReader(resp.Body)
	c.wg.Add(connectionWorkerCount)

	go c.processMessages()
	go c.managePings(requestCtx, token)

	c.mu.Unlock()

	return nil
}

// Receive receives a decomposed event from the connection
// This implements the alexa.Connection interface.
func (c *HTTP2Connection) Receive() (*alexaapimodels.Event, error) {
	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()

	if closed {
		return nil, alexaapimodels.NewClosedError("cannot receive: connection is closed")
	}

	pending := c.swapPendingError(nil)
	if pending != nil {
		return c.queuedEventBefore(pending)
	}

	select {
	case msg, ok := <-c.messageChan:
		if !ok {
			return nil, alexaapimodels.NewClosedError("message channel closed")
		}

		return msg, nil
	case err, ok := <-c.errChan:
		if !ok {
			return nil, alexaapimodels.NewClosedError("error channel closed")
		}

		return c.queuedEventBefore(err)
	case <-c.ctx.Done():
		return nil, alexaapimodels.NewClosedError("context cancelled")
	}
}

// queuedEventBefore returns an event that arrived before streamErr, and keeps the error
// for the next Receive. It returns streamErr once no event is queued.
func (c *HTTP2Connection) queuedEventBefore(streamErr error) (*alexaapimodels.Event, error) {
	select {
	case msg, ok := <-c.messageChan:
		if ok {
			_ = c.swapPendingError(streamErr)

			return msg, nil
		}
	default:
	}

	return nil, streamErr
}

// swapPendingError returns the error that Receive kept, and puts next in its place.
func (c *HTTP2Connection) swapPendingError(next error) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	pending := c.pendingErr
	c.pendingErr = next

	return pending
}

// Send sends a message through the connection
// This implements the alexa.Connection interface
// Note: The Python implementation doesn't show sending messages, but we implement the interface.
func (c *HTTP2Connection) Send(_ *alexamodels.Message) error {
	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()

	if closed {
		return alexaapimodels.NewClosedError("cannot send: connection is closed")
	}

	// The event stream currently supports receiving only; the API method reports
	// that sending is unavailable until the provider protocol exposes it.
	return alexaapimodels.NewConnectionError("sending messages not yet implemented", nil)
}

// Close closes the connection
// This implements the alexa.Connection interface.
func (c *HTTP2Connection) Close() error {
	c.mu.Lock()

	if c.closed {
		c.mu.Unlock()

		return nil
	}

	c.closed = true
	response := c.response
	requestCancel := c.requestCancel
	stopCloseHook := c.stopCloseHook
	stopParentHook := c.stopParentHook
	c.mu.Unlock()

	c.cancel()

	if requestCancel != nil {
		requestCancel()
	}

	if stopCloseHook != nil {
		stopCloseHook()
	}

	if stopParentHook != nil {
		stopParentHook()
	}

	if response != nil {
		_ = response.Body.Close()
	}

	c.wg.Wait()

	c.mu.Lock()

	if c.response != nil {
		_ = c.response.Body.Close()
		c.response = nil
	}

	// Close channels safely (only once)
	if !c.channelsClosed {
		close(c.messageChan)
		close(c.errChan)
		c.channelsClosed = true
	}

	c.mu.Unlock()

	if c.owner != nil {
		c.owner.untrackEventConnection(c)
	}

	return nil
}

// processMessages processes incoming messages from the streaming response.
func (c *HTTP2Connection) processMessages() {
	defer c.wg.Done()
	defer func() {
		c.mu.Lock()

		if c.response != nil {
			_ = c.response.Body.Close()
		}

		c.mu.Unlock()
	}()

	for {
		select {
		case <-c.ctx.Done():
			return
		default:
			c.mu.RLock()
			reader := c.responseReader
			c.mu.RUnlock()

			if reader == nil {
				return
			}

			parsedEvents, continueReading := c.readStreamEvents(reader)
			if !continueReading {
				return
			}

			for _, parsedEvent := range parsedEvents {
				select {
				case c.messageChan <- parsedEvent:
				case <-c.ctx.Done():
					return
				}
			}
		}
	}
}

func (c *HTTP2Connection) readStreamEvents(reader *bufio.Reader) ([]*alexaapimodels.Event, bool) {
	framing := apiroutes.DirectiveFraming

	line, err := reader.ReadString(framing.LineDelimiter)
	if err != nil {
		if errors.Is(err, io.EOF) {
			c.reportStreamError(alexaapimodels.NewConnectionError("connection closed by server", err))
		} else {
			c.reportStreamError(alexaapimodels.NewNetworkError("failed to read message", err))
		}

		return nil, false
	}

	if framing.TrimWhitespace {
		line = strings.TrimSpace(line)
	}

	if strings.HasPrefix(line, framing.BoundaryPrefix) {
		if c.boundary == "" {
			c.boundary = line
		}

		return nil, true
	}

	if strings.Contains(line, framing.AuthenticationFailureMarker) {
		c.reportStreamError(alexaapimodels.NewAuthenticationError(line, http.StatusUnauthorized))

		return nil, false
	}

	if strings.HasPrefix(line, framing.ContentTypePrefix) ||
		(framing.SkipEmptyLines && line == "") ||
		(c.boundary != "" && strings.HasPrefix(line, c.boundary)) {
		return nil, true
	}

	c.dispatchRawDirectiveLine(line)

	// Decode the implementation-derived directive model. The schema does not
	// claim to be a provider-verified contract.
	var directiveMessage alexamodels.DirectiveMessage
	{
		err := json.Unmarshal([]byte(line), &directiveMessage)
		if err != nil {
			c.countSkipped(rawDirectiveKind(line))

			return nil, true
		}
	}

	parsedEvents, skipped := readableEvents(&directiveMessage)
	if len(parsedEvents) == 0 && len(skipped) == 0 {
		c.countSkipped(rawDirectiveKind(line))
	}

	for _, kind := range skipped {
		c.countSkipped(kind)
	}

	return parsedEvents, true
}

// Skipped returns how many updates this connection received but could not turn into
// events, by kind. A kind is a metric name, or "Namespace/Name" for a directive that
// carries no rendering updates. It never contains payloads or endpoint IDs.
func (c *HTTP2Connection) Skipped() map[string]int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return maps.Clone(c.skipped)
}

func (c *HTTP2Connection) countSkipped(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.skipped == nil {
		c.skipped = make(map[string]int)
	}

	if _, known := c.skipped[kind]; !known && len(c.skipped) >= skippedKindLimit {
		kind = skippedKindOther
	}

	c.skipped[kind]++
}

func rawDirectiveKind(line string) string {
	directive, ok := parseRawDirective([]byte(line))
	if !ok {
		return skippedKindUnreadable
	}

	return directive.Header.Namespace + "/" + directive.Header.Name
}

func (c *HTTP2Connection) dispatchRawDirectiveLine(line string) {
	if c.directiveChan == nil || !strings.HasPrefix(strings.TrimSpace(line), "{") {
		return
	}

	directive, ok := parseRawDirective([]byte(line))
	if !ok {
		return
	}

	select {
	case c.directiveChan <- directive:
	default:
	}
}

func parseRawDirective(data []byte) (*alexaapimodels.Directive, bool) {
	var message alexamodels.AVSDirectiveMessage
	if err := json.Unmarshal(data, &message); err != nil {
		return nil, false
	}

	if message.Directive.Header.Namespace == "" || message.Directive.Header.Name == "" {
		return nil, false
	}

	directive := wireDirectiveToPublic(message.Directive)
	return &directive, true
}

func parseDirectiveResponseBody(body []byte, contentType string) []alexaapimodels.Directive {
	var directives []alexaapimodels.Directive

	appendBody := func(data []byte) {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return
		}

		if directive, ok := parseRawDirective(trimmed); ok {
			directives = append(directives, *directive)
			return
		}

		scanner := bufio.NewScanner(bytes.NewReader(trimmed))
		scanner.Buffer(make([]byte, 0, 64*1024), avsDirectiveMaxLineBytes)

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if directive, ok := parseRawDirective([]byte(line)); ok {
				directives = append(directives, *directive)
			}
		}
	}

	mediaType := strings.ToLower(contentType)
	if strings.HasPrefix(mediaType, "multipart/") {
		if boundaryIndex := strings.Index(mediaType, "boundary="); boundaryIndex >= 0 {
			boundary := strings.Trim(strings.TrimSpace(contentType[boundaryIndex+len("boundary="):]), `"`)
			reader := multipart.NewReader(bytes.NewReader(body), boundary)
			for {
				part, err := reader.NextPart()
				if err != nil {
					break
				}

				partBody, _ := io.ReadAll(part)
				_ = part.Close()
				appendBody(partBody)
			}

			if len(directives) > 0 {
				return directives
			}
		}
	}

	appendBody(body)
	return directives
}

// SendEvent posts one AVS event using the event POST route and returns any
// directives carried in the synchronous response or dispatched to a sink.
func (c *HTTP2Connection) SendEvent(
	ctx context.Context,
	req alexaapimodels.SendEventRequest,
) (*alexaapimodels.SendEventResponse, error) {
	normalized, err := normalizeSendEventRequest(req)
	if err != nil {
		return nil, err
	}

	envelope, err := sendEventRequestToWire(normalized)
	if err != nil {
		return nil, err
	}

	metadata, err := json.Marshal(envelope)
	if err != nil {
		return nil, &alexaapimodels.BadRequestError{Message: "encode event metadata", Err: err}
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.SetBoundary("go-alexa-event-" + normalized.MessageID); err != nil {
		return nil, &alexaapimodels.BadRequestError{Message: "set event multipart boundary", Err: err}
	}
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", `form-data; name="metadata"`)
	partHeader.Set("Content-Type", "application/json")
	part, err := writer.CreatePart(partHeader)
	if err != nil {
		return nil, &alexaapimodels.BadRequestError{Message: "create event metadata part", Err: err}
	}

	if _, err := part.Write(metadata); err != nil {
		return nil, &alexaapimodels.BadRequestError{Message: "write event metadata part", Err: err}
	}

	if err := writer.Close(); err != nil {
		return nil, &alexaapimodels.BadRequestError{Message: "close event metadata body", Err: err}
	}

	token, err := c.getToken(ctx)
	if err != nil {
		return nil, err
	}

	postCtx, cancel := context.WithTimeout(ctx, eventSendTimeout)
	defer cancel()

	url := fmt.Sprintf("https://%s%s", c.authority, apiroutes.PathSendAVSEvent)
	httpReq, err := http.NewRequestWithContext(postCtx, apiroutes.MethodSendAVSEvent, url, bytes.NewReader(body.Bytes()))
	if err != nil {
		return nil, &alexaapimodels.NetworkError{Message: "create event request", Err: err}
	}

	httpReq.Header.Set(apiroutes.HeaderAuthorization, "Bearer "+token)
	httpReq.Header.Set(apiroutes.HeaderContentType, writer.FormDataContentType())
	httpReq.Header.Set(apiroutes.HeaderAccept, "*/*")

	response, err := c.client.Do(httpReq)
	if err != nil {
		return nil, &alexaapimodels.NetworkError{Message: "post AVS event", Err: err}
	}

	defer func() { _ = response.Body.Close() }()

	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, &alexaapimodels.NetworkError{Message: "read AVS event response", Err: err}
	}

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		truncated := strings.TrimSpace(string(responseBody))
		if len(truncated) > eventErrorBodyMaxBytes {
			truncated = truncated[:eventErrorBodyMaxBytes]
		}

		return nil, alexaapimodels.NewHTTPError(response, truncated)
	}

	directives := parseDirectiveResponseBody(responseBody, response.Header.Get(apiroutes.HeaderContentType))
	if c.directiveChan != nil {
		for i := range directives {
			directiveCopy := directives[i]
			select {
			case c.directiveChan <- &directiveCopy:
			default:
			}
		}
	}

	return &alexaapimodels.SendEventResponse{
		StatusCode: response.StatusCode,
		Directives: directives,
	}, nil
}

// getToken retrieves the bearer token.
func (c *HTTP2Connection) getToken(ctx context.Context) (string, error) {
	if c.bearerToken != "" {
		return c.bearerToken, nil
	}

	if c.tokenGetter != nil {
		token, err := c.tokenGetter(ctx)
		if err != nil {
			return "", alexaapimodels.NewTokenError("failed to get token from token getter", err)
		}

		return token, nil
	}

	return "", alexaapimodels.NewTokenError("no token available", nil)
}

// reportStreamError applies backpressure when the error queue is full. Close
// cancels the context and unblocks this send if the caller stops receiving.
func (c *HTTP2Connection) reportStreamError(err error) {
	select {
	case c.errChan <- err:
	case <-c.ctx.Done():
	}
}

// managePings sends periodic ping requests to keep the connection alive.
func (c *HTTP2Connection) managePings(ctx context.Context, token string) {
	defer c.wg.Done()

	ticker := time.NewTicker(keepaliveInterval)
	defer ticker.Stop()

	// Send initial ping
	err := c.ping(ctx, token)
	if err != nil {
		c.reportStreamError(err)
	}

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			err := c.ping(ctx, token)
			if err != nil {
				c.reportStreamError(err)
				// If ping fails with 403, it might be an auth error
				if alexaapimodels.IsHTTPStatusCode(err, http.StatusForbidden) ||
					alexaapimodels.IsAuthenticationError(err) {
					return
				}
			}
		}
	}
}

// ping sends a ping request to the server.
func (c *HTTP2Connection) ping(ctx context.Context, token string) error {
	url := fmt.Sprintf("https://%s%s", c.authority, apiroutes.PathPingDirectiveStream)

	req, err := http.NewRequestWithContext(ctx, apiroutes.MethodPingDirectiveStream, url, nil)
	if err != nil {
		return alexaapimodels.NewPingError(0, "failed to create ping request", err)
	}

	req.Header.Set(apiroutes.HeaderAuthorization, "Bearer "+token)

	resp, err := c.client.Do(req)
	if err != nil {
		return alexaapimodels.NewPingError(0, "ping request failed", err)
	}

	defer func() {
		_ = resp.Body.Close()
	}()

	c.mu.Lock()
	c.lastPing = time.Now()
	c.mu.Unlock()

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(resp.Body)

		return alexaapimodels.NewAuthenticationError("ping authentication failed: "+string(body), resp.StatusCode)
	}

	// Response status is 204 NO CONTENT
	if resp.StatusCode != http.StatusNoContent && (resp.StatusCode >= http.StatusBadRequest) {
		body, _ := io.ReadAll(resp.Body)

		return alexaapimodels.NewPingError(
			resp.StatusCode,
			fmt.Sprintf("ping returned status %d: %s", resp.StatusCode, string(body)),
			nil,
		)
	}

	return nil
}

// ConnectionState represents the state of an HTTP/2 connection.
type ConnectionState int

const (
	// ConnectionStateDisconnected indicates the connection is not established.
	ConnectionStateDisconnected ConnectionState = iota
	// ConnectionStateConnecting indicates the connection is being established.
	ConnectionStateConnecting
	// ConnectionStateConnected indicates the connection is active.
	ConnectionStateConnected
	// ConnectionStateReconnecting indicates the connection is reconnecting.
	ConnectionStateReconnecting
)
