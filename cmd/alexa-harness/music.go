package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

const (
	musicProviderAmazon = "amazon"
	musicProviderTuneIn = "tunein"

	defaultMusicPhraseAmazon = "music"
	defaultMusicPhraseTuneIn = "NPR"
	defaultMusicDuration     = 20 * time.Second
	maxMusicDuration         = 15 * time.Minute
	musicDirectiveWait       = 20 * time.Second
	audioPlayerNamespace     = "AudioPlayer"
	audioPlayerPayloadVer    = "1.3"
	maxPlaylistBytes         = 1 << 20
	maxPlaylistHops          = 4
	musicReadBufferSize      = 32 * 1024
	musicPlaylistChunkSize   = 4096
)

type musicProgressReport struct {
	Delay    int64 `json:"progressReportDelayInMilliseconds"`
	Interval int64 `json:"progressReportIntervalInMilliseconds"`
}

type musicHTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type musicHTTPHeaders map[string][]musicHTTPHeader

func (h *musicHTTPHeaders) UnmarshalJSON(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 || string(bytes.TrimSpace(data)) == "null" {
		return nil
	}

	var raw map[string]json.RawMessage

	err := json.Unmarshal(data, &raw)
	if err != nil {
		return err
	}

	headers := make(musicHTTPHeaders, len(raw))

	for category, value := range raw {
		trimmed := bytes.TrimSpace(value)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			continue
		}

		if trimmed[0] == '[' {
			var list []musicHTTPHeader

			err := json.Unmarshal(trimmed, &list)
			if err != nil {
				return err
			}

			headers[category] = list

			continue
		}

		var single musicHTTPHeader

		err := json.Unmarshal(trimmed, &single)
		if err != nil {
			return err
		}

		headers[category] = []musicHTTPHeader{single}
	}

	*h = headers

	return nil
}

type musicAudioStream struct {
	URL                  string               `json:"url"`
	Token                string               `json:"token"`
	OffsetInMilliseconds int64                `json:"offsetInMilliseconds"`
	ExpiryTime           string               `json:"expiryTime"`
	InterruptedBehavior  string               `json:"interruptedBehavior"`
	StreamFormat         string               `json:"streamFormat"`
	ProgressReport       *musicProgressReport `json:"progressReport"`
	HTTPHeaders          musicHTTPHeaders     `json:"httpHeaders"`
}

type musicPlayDirectivePayload struct {
	PlayBehavior string `json:"playBehavior"`
	AudioItem    struct {
		AudioItemID string           `json:"audioItemId"`
		Stream      musicAudioStream `json:"stream"`
	} `json:"audioItem"`
}

type musicSummary struct {
	Provider                 string   `json:"provider"`
	ProviderID               string   `json:"providerId"`
	Phrase                   string   `json:"phrase"`
	Directives               []string `json:"directives"`
	ClearQueueReceived       bool     `json:"clearQueueReceived"`
	PlayReceived             bool     `json:"playReceived"`
	PlayBehavior             string   `json:"playBehavior,omitempty"`
	SpeakDirectives          int      `json:"speakDirectives"`
	ProgressReportIntervalMs int64    `json:"progressReportIntervalMs,omitempty"`
	HTTPHeadersPresent       bool     `json:"httpHeadersPresent"`
	DRMHeadersPresent        bool     `json:"drmHeadersPresent"`
	StreamKind               string   `json:"streamKind,omitempty"`
	PlaylistHops             int      `json:"playlistHops"`
	ContentType              string   `json:"contentType,omitempty"`
	AudioReceived            bool     `json:"audioReceived"`
	FirstAudioMs             int64    `json:"firstAudioMs,omitempty"`
	BytesRead                int64    `json:"bytesRead"`
	SegmentsRead             int      `json:"segmentsRead"`
	Completed                bool     `json:"completed"`
	StoppedAtDuration        bool     `json:"stoppedAtDuration"`
	PlaybackQueueClearedSent bool     `json:"playbackQueueClearedSent"`
	PlaybackStartedSent      bool     `json:"playbackStartedSent"`
	PlaybackStoppedSent      bool     `json:"playbackStoppedSent"`
	PlaybackFinishedSent     bool     `json:"playbackFinishedSent"`
	PlaybackFailedSent       bool     `json:"playbackFailedSent"`
}

type musicProbe struct {
	client  *avsEventClient
	summary musicSummary
	started time.Time
	play    *musicPlayDirectivePayload
}

type audioStreamResult struct {
	Kind         string
	ContentType  string
	Bytes        int64
	Segments     int
	Completed    bool
	PlaylistHops int
}

type hlsByteRange struct {
	Length    int64
	Offset    int64
	HasOffset bool
}

type hlsSegment struct {
	URI       string
	Duration  time.Duration
	ByteRange *hlsByteRange
}

type hlsPlaylist struct {
	Variants []string
	MapURI   string
	Segments []hlsSegment
	EndList  bool
}

func cookieDomainForRegion(region alexaapimodels.Region) string {
	switch region {
	case alexaapimodels.RegionEU:
		return "amazon.co.uk"
	case alexaapimodels.RegionJP:
		return "amazon.co.jp"
	default:
		return "amazon.com"
	}
}

func providerConfig(value string) (alexaapimodels.ProviderID, string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", musicProviderAmazon, "amazon_music", "amazon-music":
		return alexaapimodels.ProviderIDAmazon, defaultMusicPhraseAmazon, nil
	case musicProviderTuneIn, "tune_in", "tune-in":
		return alexaapimodels.ProviderIDTuneIn, defaultMusicPhraseTuneIn, nil
	default:
		return "", "", fmt.Errorf("unsupported provider %q; use amazon or tunein", value)
	}
}

func newMusicSession(
	ctx context.Context,
	stateDir string,
) (*alexa.Session, savedCredentials, error) {
	credentials, err := loadSavedCredentials(stateDir)
	if err != nil {
		return nil, savedCredentials{}, err
	}

	if credentials.AccessToken == "" {
		return nil, savedCredentials{}, errors.New("saved credentials have no access token; run refresh or login again")
	}

	if credentials.RefreshToken == "" {
		return nil, savedCredentials{}, errors.New("saved credentials have no refresh token; run login start")
	}

	if credentials.DeviceRegistration.DeviceType == "" ||
		credentials.DeviceRegistration.DeviceSerial == "" {
		return nil, savedCredentials{}, errors.New("saved credentials have no device registration; run login start")
	}

	regionName := credentials.Region
	if regionName == "" {
		regionName = defaultHarnessRegion
	}

	region, err := parseRegion(regionName)
	if err != nil {
		return nil, savedCredentials{}, err
	}

	client, err := newClient(region)
	if err != nil {
		return nil, savedCredentials{}, err
	}

	domain := cookieDomainForRegion(region)

	refreshSession, err := client.NewSession(alexa.WithRefreshToken(credentials.RefreshToken))
	if err != nil {
		return nil, savedCredentials{}, fmt.Errorf("create refresh session: %w", err)
	}

	cookies, err := refreshSession.ExchangeRefreshTokenForCookies(ctx, domain)

	_ = refreshSession.Close()

	if err != nil {
		return nil, savedCredentials{}, fmt.Errorf("exchange refresh token for cookies: %w", err)
	}

	if len(cookies) == 0 {
		return nil, savedCredentials{}, errors.New("cookie exchange returned no cookies")
	}

	cookieSession, err := client.NewSession(
		alexa.WithBearerToken(credentials.AccessToken),
		alexa.WithCookies(cookies),
	)
	if err != nil {
		return nil, savedCredentials{}, fmt.Errorf("create cookie session: %w", err)
	}

	csrfToken, csrfErr := cookieSession.GetCSRFToken(ctx)
	if csrfErr != nil {
		_ = cookieSession.Close()

		return nil, savedCredentials{}, fmt.Errorf("retrieve CSRF token: %w", csrfErr)
	}

	userInfo, userErr := cookieSession.GetUserInfo(ctx, alexaapimodels.UserInfoRequest{})
	_ = cookieSession.Close()

	if userErr != nil {
		return nil, savedCredentials{}, fmt.Errorf("get account profile: %w", userErr)
	}

	cookies[domain+":csrf"] = &http.Cookie{Name: "csrf", Value: csrfToken}

	session, err := client.NewSession(
		alexa.WithBearerToken(credentials.AccessToken),
		alexa.WithCookies(cookies),
		alexa.WithCSRFToken(csrfToken),
		alexa.WithCustomerID(userInfo.ID),
	)
	if err != nil {
		return nil, savedCredentials{}, fmt.Errorf("create music session: %w", err)
	}

	return session, credentials, nil
}

func runMusic(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("music", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	providerFlag := fs.String("provider", musicProviderAmazon, "music provider: amazon or tunein")
	phraseFlag := fs.String("phrase", "", "search phrase (defaults per provider)")
	duration := fs.Duration("duration", defaultMusicDuration, "how long to stream the audio for")
	confirmed := fs.Bool("yes", false, "confirm starting real music playback on this endpoint")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	if *duration <= 0 || *duration > maxMusicDuration {
		return fmt.Errorf("--duration must be between 0 and %s", maxMusicDuration)
	}

	providerID, defaultPhrase, err := providerConfig(*providerFlag)
	if err != nil {
		return err
	}

	phrase := strings.TrimSpace(*phraseFlag)
	if phrase == "" {
		phrase = defaultPhrase
	}

	stateDir := stateDirectory(*stateDirFlag)

	session, credentials, err := newMusicSession(ctx, stateDir)
	if err != nil {
		return err
	}
	defer func() { _ = session.Close() }()

	if err := session.PublishViewerCapabilities(ctx, alexa.DefaultViewerCapabilities()); err != nil {
		return fmt.Errorf("publish viewer capabilities: %w", err)
	}

	client := newAVSEventClient(
		credentials.AccessToken,
		eventAuthorityForRegion(credentials.Region),
	)
	if err := client.Open(ctx); err != nil {
		client.Close()

		return err
	}
	defer client.Close()

	probe := &musicProbe{
		client:  client,
		started: time.Now(),
		summary: musicSummary{
			Provider:   strings.ToLower(strings.TrimSpace(*providerFlag)),
			ProviderID: string(providerID),
			Phrase:     phrase,
		},
	}

	target := &alexaapimodels.Endpoint{
		DeviceType:         credentials.DeviceRegistration.DeviceType,
		DeviceSerialNumber: credentials.DeviceRegistration.DeviceSerial,
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    target,
		Namespace: alexaapimodels.FeatureNameAudioPlayer,
		Name:      alexaapimodels.FeatureOperationNamePlay,
		Payload: alexaapimodels.ControlAudioPlayerPayload{
			ProviderID:   providerID,
			SearchPhrase: phrase,
		},
	})
	if err != nil {
		return fmt.Errorf("trigger music playback: %w", err)
	}

	if response != nil && len(response.Errors) > 0 {
		return fmt.Errorf("music trigger returned errors: %s", response.Errors[0].Message)
	}

	if err := probe.waitForPlay(ctx); err != nil {
		_ = writeJSON(os.Stdout, probe.summary)

		return err
	}

	if err := probe.playAudio(ctx, *duration); err != nil {
		_ = writeJSON(os.Stdout, probe.summary)

		return err
	}

	return writeJSON(os.Stdout, probe.summary)
}

func (p *musicProbe) recordDirective(directive avsDirective) {
	name := directive.Header.Namespace + "/" + directive.Header.Name

	for _, existing := range p.summary.Directives {
		if existing == name {
			return
		}
	}

	p.summary.Directives = append(p.summary.Directives, name)
}

func (p *musicProbe) waitForPlay(ctx context.Context) error {
	timer := time.NewTimer(musicDirectiveWait)
	defer timer.Stop()

	for p.play == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case streamErr := <-p.client.errs:
			return fmt.Errorf("directive stream failed: %w", streamErr)
		case directive := <-p.client.directives:
			p.recordDirective(directive)

			if p.handleDirective(ctx, directive) {
				continue
			}
		case <-timer.C:
			return errors.New("timed out waiting for AudioPlayer.Play directive")
		}
	}

	return nil
}

func (p *musicProbe) handleDirective(ctx context.Context, directive avsDirective) bool {
	namespace := directive.Header.Namespace
	name := directive.Header.Name

	switch {
	case namespace == audioPlayerNamespace && name == "ClearQueue":
		p.summary.ClearQueueReceived = true
		if err := p.sendAudioPlayerEvent(ctx, "PlaybackQueueCleared", map[string]any{}); err == nil {
			p.summary.PlaybackQueueClearedSent = true
		}

		return true
	case namespace == audioPlayerNamespace && name == "Play":
		var payload musicPlayDirectivePayload
		if err := json.Unmarshal(directive.Payload, &payload); err != nil {
			return true
		}

		p.play = &payload
		p.summary.PlayReceived = true
		p.summary.PlayBehavior = payload.PlayBehavior
		p.summary.HTTPHeadersPresent = len(payload.AudioItem.Stream.HTTPHeaders) > 0
		if len(payload.AudioItem.Stream.HTTPHeaders["key"]) > 0 {
			p.summary.DRMHeadersPresent = true
		}

		if payload.AudioItem.Stream.ProgressReport != nil {
			p.summary.ProgressReportIntervalMs = payload.AudioItem.Stream.ProgressReport.Interval
		}

		return false
	case namespace == "SpeechSynthesizer" && name == "Speak":
		p.summary.SpeakDirectives++

		return true
	case namespace == audioPlayerNamespace && name == "Stop":
		return false
	default:
		return true
	}
}

func (p *musicProbe) sendAudioPlayerEvent(
	ctx context.Context,
	name string,
	payload any,
) error {
	_, _, err := p.client.SendEvent(
		ctx,
		audioPlayerNamespace,
		name,
		audioPlayerPayloadVer,
		"",
		payload,
	)

	return err
}

func (p *musicProbe) sendPlaybackStarted(ctx context.Context) error {
	if p.play == nil {
		return errors.New("no play directive available")
	}

	stream := p.play.AudioItem.Stream

	err := p.sendAudioPlayerEvent(ctx, "PlaybackStarted", map[string]any{
		"token":                stream.Token,
		"offsetInMilliseconds": stream.OffsetInMilliseconds,
	})
	if err != nil {
		return fmt.Errorf("send PlaybackStarted: %w", err)
	}

	p.summary.PlaybackStartedSent = true

	return nil
}

func (p *musicProbe) sendPlaybackStopped(ctx context.Context) {
	if p.play == nil || !p.summary.PlaybackStartedSent || p.summary.PlaybackStoppedSent {
		return
	}

	stream := p.play.AudioItem.Stream

	err := p.sendAudioPlayerEvent(ctx, "PlaybackStopped", map[string]any{
		"token":                stream.Token,
		"offsetInMilliseconds": p.currentOffsetMilliseconds(),
	})
	if err == nil {
		p.summary.PlaybackStoppedSent = true
	}
}

func (p *musicProbe) sendPlaybackFinished(ctx context.Context) {
	if p.play == nil || !p.summary.PlaybackStartedSent || p.summary.PlaybackFinishedSent {
		return
	}

	stream := p.play.AudioItem.Stream

	err := p.sendAudioPlayerEvent(ctx, "PlaybackFinished", map[string]any{
		"token":                stream.Token,
		"offsetInMilliseconds": p.currentOffsetMilliseconds(),
	})
	if err == nil {
		p.summary.PlaybackFinishedSent = true
	}
}

func (p *musicProbe) sendPlaybackFailed(ctx context.Context, failure error) {
	if p.play == nil || p.summary.PlaybackFailedSent {
		return
	}

	stream := p.play.AudioItem.Stream
	message := failure.Error()
	if len(message) > 240 {
		message = message[:240]
	}

	err := p.sendAudioPlayerEvent(ctx, "PlaybackFailed", map[string]any{
		"token": stream.Token,
		"currentPlaybackState": map[string]any{
			"token":                stream.Token,
			"offsetInMilliseconds": p.currentOffsetMilliseconds(),
			"playerActivity":       "IDLE",
		},
		"error": map[string]any{
			"type":    "MEDIA_ERROR_INTERNAL_DEVICE_ERROR",
			"message": message,
		},
	})
	if err == nil {
		p.summary.PlaybackFailedSent = true
	}
}

func (p *musicProbe) currentOffsetMilliseconds() int64 {
	if p.play == nil {
		return 0
	}

	offset := p.play.AudioItem.Stream.OffsetInMilliseconds
	elapsed := time.Since(p.started).Milliseconds()

	return offset + elapsed
}

func (p *musicProbe) playAudio(ctx context.Context, duration time.Duration) error {
	if p.play == nil {
		return errors.New("no play directive available")
	}

	stream := p.play.AudioItem.Stream
	if strings.TrimSpace(stream.URL) == "" {
		err := errors.New("play directive carried no stream URL")
		p.sendPlaybackFailed(ctx, err)

		return err
	}

	streamCtx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()

	playStart := time.Now()

	result, err := p.streamAudio(streamCtx, stream.URL, stream.HTTPHeaders, playStart)
	if err != nil {
		p.sendPlaybackFailed(ctx, err)

		return err
	}

	p.summary.StreamKind = result.Kind
	p.summary.PlaylistHops = result.PlaylistHops
	p.summary.ContentType = result.ContentType
	p.summary.BytesRead = result.Bytes
	p.summary.SegmentsRead = result.Segments
	p.summary.AudioReceived = result.Bytes > 0
	p.summary.Completed = result.Completed

	if result.Completed {
		p.sendPlaybackFinished(ctx)
	} else {
		p.summary.StoppedAtDuration = true
		p.sendPlaybackStopped(ctx)
	}

	return nil
}

func (p *musicProbe) streamAudio(
	ctx context.Context,
	initialURL string,
	headers musicHTTPHeaders,
	playStart time.Time,
) (audioStreamResult, error) {
	return p.streamAudioWithHops(ctx, initialURL, headers, playStart, 0)
}

func (p *musicProbe) streamAudioWithHops(
	ctx context.Context,
	rawURL string,
	headers musicHTTPHeaders,
	playStart time.Time,
	hops int,
) (audioStreamResult, error) {
	if hops > maxPlaylistHops {
		return audioStreamResult{}, errors.New("too many playlist redirects")
	}

	result := audioStreamResult{PlaylistHops: hops}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return result, fmt.Errorf("create audio request: %w", err)
	}

	applyMusicHeaders(req, headers, "manifest")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return result, fmt.Errorf("fetch audio stream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return result, fmt.Errorf("audio stream returned HTTP %d", resp.StatusCode)
	}

	contentType := musicContentType(resp.Header.Get("Content-Type"))
	result.ContentType = contentType

	reader := bufio.NewReader(resp.Body)
	peek, peekErr := reader.Peek(musicPlaylistChunkSize)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, bufio.ErrBufferFull) {
		return result, fmt.Errorf("read audio stream header: %w", peekErr)
	}

	if isHLSPlaylist(contentType, peek) || isPlaylistURL(rawURL, contentType) {
		body, readErr := io.ReadAll(io.LimitReader(io.MultiReader(bytes.NewReader(peek), reader), maxPlaylistBytes))
		if readErr != nil {
			return result, fmt.Errorf("read playlist: %w", readErr)
		}

		if isHLSPlaylist(contentType, body) {
			return p.streamHLS(ctx, resp.Request.URL, headers, playStart, hops, body)
		}

		nextURL, found := extractPlaylistURL(body)
		if !found {
			return result, errors.New("playlist contained no playable URL")
		}

		resolved, resolveErr := resp.Request.URL.Parse(nextURL)
		if resolveErr != nil {
			return result, fmt.Errorf("resolve playlist URL: %w", resolveErr)
		}

		return p.streamAudioWithHops(ctx, resolved.String(), headers, playStart, hops+1)
	}

	result.Kind = "direct"
	firstChunk := true

	for {
		buffer := make([]byte, musicReadBufferSize)

		n, readErr := reader.Read(buffer)
		if n > 0 {
			if firstChunk {
				firstChunk = false
				if firstErr := p.recordFirstAudio(ctx, playStart); firstErr != nil {
					return result, firstErr
				}
			}

			result.Bytes += int64(n)
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				result.Completed = true

				return result, nil
			}

			if ctx.Err() != nil {
				return result, nil
			}

			return result, fmt.Errorf("read audio stream: %w", readErr)
		}

		if ctx.Err() != nil {
			return result, nil
		}
	}
}

func (p *musicProbe) recordFirstAudio(ctx context.Context, playStart time.Time) error {
	if p.summary.AudioReceived {
		return nil
	}

	p.summary.AudioReceived = true
	p.summary.FirstAudioMs = time.Since(playStart).Milliseconds()

	return p.sendPlaybackStarted(ctx)
}

func (p *musicProbe) streamHLS(
	ctx context.Context,
	baseURL *url.URL,
	headers musicHTTPHeaders,
	playStart time.Time,
	hops int,
	body []byte,
) (audioStreamResult, error) {
	result := audioStreamResult{Kind: "hls", PlaylistHops: hops}
	playlist, err := parseHLSPlaylist(body, baseURL)
	if err != nil {
		return result, err
	}

	if len(playlist.Variants) > 0 {
		variantPlaylist, variantContentType, variantHops, variantErr := p.fetchHLSVariant(
			ctx, playlist.Variants[0], headers, hops,
		)
		if variantErr != nil {
			return result, variantErr
		}

		playlist = variantPlaylist
		result.ContentType = variantContentType
		result.PlaylistHops = variantHops
	}

	if playlist.MapURI != "" {
		if err := p.readAudioURL(ctx, playlist.MapURI, headers, playStart, &result); err != nil {
			return result, err
		}
	}

	for _, segment := range playlist.Segments {
		if ctx.Err() != nil {
			result.Completed = false

			//nolint:nilerr // Reaching the requested probe duration is a normal stop.
			return result, nil
		}

		if err := p.readAudioURLWithRange(ctx, segment.URI, headers, playStart, segment.ByteRange, &result); err != nil {
			return result, err
		}

		result.Segments++

		if segment.Duration > 0 && ctx.Err() == nil {
			waitTimer := time.NewTimer(segment.Duration)

			select {
			case <-ctx.Done():
				waitTimer.Stop()

				return result, nil
			case <-waitTimer.C:
			}
		}
	}

	result.Completed = playlist.EndList || len(playlist.Segments) == 0

	return result, nil
}

func (p *musicProbe) fetchHLSVariant(
	ctx context.Context,
	variantURL string,
	headers musicHTTPHeaders,
	hops int,
) (hlsPlaylist, string, int, error) {
	if hops >= maxPlaylistHops {
		return hlsPlaylist{}, "", hops, errors.New("too many playlist redirects")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, variantURL, nil)
	if err != nil {
		return hlsPlaylist{}, "", hops, fmt.Errorf("create HLS variant request: %w", err)
	}

	applyMusicHeaders(req, headers, "manifest")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return hlsPlaylist{}, "", hops, fmt.Errorf("fetch HLS variant: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return hlsPlaylist{}, "", hops, fmt.Errorf("HLS variant returned HTTP %d", resp.StatusCode)
	}

	variantBody, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylistBytes))
	if err != nil {
		return hlsPlaylist{}, "", hops, fmt.Errorf("read HLS variant: %w", err)
	}

	variantPlaylist, err := parseHLSPlaylist(variantBody, resp.Request.URL)
	if err != nil {
		return hlsPlaylist{}, "", hops, err
	}

	return variantPlaylist, musicContentType(resp.Header.Get("Content-Type")), hops + 1, nil
}

func (p *musicProbe) readAudioURL(
	ctx context.Context,
	rawURL string,
	headers musicHTTPHeaders,
	playStart time.Time,
	result *audioStreamResult,
) error {
	return p.readAudioURLWithRange(ctx, rawURL, headers, playStart, nil, result)
}

func (p *musicProbe) readAudioURLWithRange(
	ctx context.Context,
	rawURL string,
	headers musicHTTPHeaders,
	playStart time.Time,
	byteRange *hlsByteRange,
	result *audioStreamResult,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("create audio segment request: %w", err)
	}

	applyMusicHeaders(req, headers, "audioSegment")
	if byteRange != nil {
		end := byteRange.Offset + byteRange.Length - 1
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", byteRange.Offset, end))
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}

		return fmt.Errorf("fetch audio segment: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("audio segment returned HTTP %d", resp.StatusCode)
	}

	result.ContentType = musicContentType(resp.Header.Get("Content-Type"))
	firstChunk := true

	for {
		buffer := make([]byte, musicReadBufferSize)

		n, readErr := resp.Body.Read(buffer)
		if n > 0 {
			if firstChunk {
				firstChunk = false
				if firstErr := p.recordFirstAudio(ctx, playStart); firstErr != nil {
					return firstErr
				}
			}

			result.Bytes += int64(n)
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}

			if ctx.Err() != nil {
				return nil
			}

			return fmt.Errorf("read audio segment: %w", readErr)
		}

		if ctx.Err() != nil {
			return nil
		}
	}
}

func applyMusicHeaders(req *http.Request, headers musicHTTPHeaders, specific string) {
	for _, entry := range headers["all"] {
		req.Header.Set(entry.Name, entry.Value)
	}

	for _, entry := range headers[specific] {
		req.Header.Set(entry.Name, entry.Value)
	}
}

func musicContentType(value string) string {
	value = strings.TrimSpace(strings.ToLower(value))
	if index := strings.Index(value, ";"); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}

	return value
}

func isHLSPlaylist(_ string, body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return bytes.HasPrefix(trimmed, []byte("#EXTM3U"))
}

func isPlaylistURL(rawURL, contentType string) bool {
	if strings.Contains(contentType, "mpegurl") ||
		strings.Contains(contentType, "scpls") ||
		strings.Contains(contentType, "playlist") {
		return true
	}

	lower := strings.ToLower(rawURL)
	return strings.HasSuffix(lower, ".m3u") ||
		strings.HasSuffix(lower, ".m3u8") ||
		strings.HasSuffix(lower, ".pls")
}

func extractPlaylistURL(body []byte) (string, bool) {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "", false
	}

	lines := strings.Split(text, "\n")
	inPlaylist := false

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		lower := strings.ToLower(line)
		if lower == "[playlist]" {
			inPlaylist = true
			continue
		}

		if strings.HasPrefix(line, "#") {
			continue
		}

		if inPlaylist {
			if index := strings.Index(line, "="); index >= 0 {
				key := strings.ToLower(strings.TrimSpace(line[:index]))
				if strings.HasPrefix(key, "file") {
					return strings.TrimSpace(line[index+1:]), true
				}
			}

			continue
		}

		if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			return line, true
		}
	}

	return "", false
}

func parseHLSPlaylist(body []byte, baseURL *url.URL) (hlsPlaylist, error) {
	var playlist hlsPlaylist

	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	expectVariant := false
	expectSegment := false
	var pendingRange *hlsByteRange
	var pendingDuration time.Duration

	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") {
			expectVariant = true
			continue
		}

		if strings.HasPrefix(line, "#EXT-X-MAP:") {
			if attribute := hlsAttribute(line, "URI"); attribute != "" {
				playlist.MapURI = resolvePlaylistReference(baseURL, attribute)
			}

			continue
		}

		if strings.HasPrefix(line, "#EXT-X-BYTERANGE:") {
			lengthText, offsetText, hasOffset := strings.Cut(strings.TrimPrefix(line, "#EXT-X-BYTERANGE:"), "@")
			length, err := strconv.ParseInt(strings.TrimSpace(lengthText), 10, 64)
			if err != nil {
				continue
			}

			byteRange := &hlsByteRange{Length: length, HasOffset: hasOffset}
			if hasOffset {
				offset, offsetErr := strconv.ParseInt(strings.TrimSpace(offsetText), 10, 64)
				if offsetErr == nil {
					byteRange.Offset = offset
				}
			}

			pendingRange = byteRange

			continue
		}

		if strings.HasPrefix(line, "#EXTINF:") {
			durationText := strings.TrimPrefix(line, "#EXTINF:")
			if index := strings.Index(durationText, ","); index >= 0 {
				durationText = durationText[:index]
			}

			seconds, err := strconv.ParseFloat(strings.TrimSpace(durationText), 64)
			if err == nil && seconds > 0 {
				pendingDuration = time.Duration(seconds * float64(time.Second))
			}

			expectSegment = true

			continue
		}

		if strings.HasPrefix(line, "#EXT-X-ENDLIST") {
			playlist.EndList = true

			continue
		}

		if strings.HasPrefix(line, "#") {
			continue
		}

		resolved := resolvePlaylistReference(baseURL, line)

		switch {
		case expectVariant:
			playlist.Variants = append(playlist.Variants, resolved)
			expectVariant = false
		case expectSegment:
			playlist.Segments = append(playlist.Segments, hlsSegment{
				URI:       resolved,
				Duration:  pendingDuration,
				ByteRange: pendingRange,
			})
			expectSegment = false
			pendingRange = nil
			pendingDuration = 0
		}
	}

	if len(playlist.Variants) == 0 && len(playlist.Segments) == 0 &&
		playlist.MapURI == "" && !playlist.EndList {
		return playlist, errors.New("HLS playlist contained no streams or segments")
	}

	return playlist, nil
}

func hlsAttribute(line, attributeName string) string {
	index := strings.Index(line, attributeName+"=")
	if index < 0 {
		return ""
	}

	value := line[index+len(attributeName)+1:]
	if strings.HasPrefix(value, `"`) {
		value = value[1:]
		if end := strings.Index(value, `"`); end >= 0 {
			return value[:end]
		}

		return value
	}

	if comma := strings.Index(value, ","); comma >= 0 {
		return value[:comma]
	}

	return strings.TrimSpace(value)
}

func resolvePlaylistReference(baseURL *url.URL, reference string) string {
	if baseURL == nil {
		return reference
	}

	resolved, err := baseURL.Parse(reference)
	if err != nil {
		return reference
	}

	return resolved.String()
}
