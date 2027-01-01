package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

func capabilityStoreURL(region alexaapimodels.Region) string {
	switch region {
	case alexaapimodels.RegionEU:
		return "https://api.eu.amazonalexa.com/v1/devices/@self/capabilities"
	case alexaapimodels.RegionJP:
		return "https://api.jp.amazonalexa.com/v1/devices/@self/capabilities"
	default:
		return "https://api.amazonalexa.com/v1/devices/@self/capabilities"
	}
}

func viewerCapabilitiesBody() map[string]any {
	return map[string]any{
		"envelopeVersion": "20160207",
		"legacyFlags": map[string]any{
			"SUPPORTS_COMMS":                            true,
			"SUPPORTS_ARBITRATION":                      true,
			"SCREEN_WIDTH":                              1170,
			"SUPPORTS_SCRUBBING":                        true,
			"SPEECH_SYNTH_SUPPORTS_TTS_URLS":            false,
			"SUPPORTS_HOME_AUTOMATION":                  true,
			"SUPPORTS_DROPIN_OUTBOUND":                  true,
			"FRIENDLY_NAME_TEMPLATE":                    "VOX",
			"SUPPORTS_SIP_OUTBOUND_CALLING":             true,
			"VOICE_PROFILE_SWITCHING_DISABLED":          true,
			"SUPPORTS_LYRICS_IN_CARD":                   false,
			"SUPPORTS_DATAMART_NAMESPACE":               "Vox",
			"SUPPORTS_VIDEO_CALLING":                    true,
			"SUPPORTS_PFM_CHANGED":                      true,
			"SUPPORTS_TARGET_PLATFORM":                  "TABLET",
			"SUPPORTS_SECURE_LOCKSCREEN":                false,
			"AUDIO_PLAYER_SUPPORTS_TTS_URLS":            false,
			"SUPPORTS_KEYS_IN_HEADER":                   false,
			"SUPPORTS_MIXING_BEHAVIOR_FOR_AUDIO_PLAYER": false,
			"AXON_SUPPORT":                              true,
			"SUPPORTS_TTS_SPEECHMARKS":                  true,
		},
		"capabilities": []any{
			map[string]any{
				"type":      "AlexaInterface",
				"interface": "Alexa.Camera.LiveViewController",
				"version":   "2.2",
				"configurations": map[string]any{
					"supportedDisplayModes": []string{"FULL_SCREEN"},
					"supportedTalkModes":    []string{"PRESS_AND_HOLD"},
				},
			},
			map[string]any{"type": "AlexaInterface", "interface": "Alexa.RTCSessionController", "version": "3.1"},
			map[string]any{
				"type":      "AlexaInterface",
				"interface": "Alexa.Mobile.Push",
				"version":   "1.1",
				"configurations": map[string]any{
					"supportedEventFormats": []any{
						map[string]any{"name": "smarthome-events", "version": "1.0.0"},
					},
				},
			},
			map[string]any{"type": "AlexaInterface", "interface": "Settings", "version": "1.0"},
			map[string]any{"type": "AlexaInterface", "interface": "System", "version": "1.0"},
			map[string]any{"type": "AlexaInterface", "interface": "Speaker", "version": "1.0"},
			map[string]any{"type": "AlexaInterface", "interface": "SpeechSynthesizer", "version": "1.0"},
			map[string]any{"type": "AlexaInterface", "interface": "SpeechRecognizer", "version": "2.1"},
			map[string]any{"type": "AlexaInterface", "interface": "AudioPlayer", "version": "1.3"},
			map[string]any{"type": "AlexaInterface", "interface": "PlaybackController", "version": "1.0"},
			map[string]any{"type": "AlexaInterface", "interface": "InteractionModel", "version": "1.1"},
		},
	}
}

func syncViewerCapabilities(ctx context.Context, region alexaapimodels.Region, accessToken string) error {
	body, err := json.Marshal(viewerCapabilitiesBody())
	if err != nil {
		return fmt.Errorf("encode viewer capabilities: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, capabilityStoreURL(region), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create capability request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "AmazonWebView/Amazon Alexa/2.2.651540.0/iOS/18.3.1/iPhone")

	resp, err := (&http.Client{Timeout: requestTimeout}).Do(req)
	if err != nil {
		return fmt.Errorf("publish capabilities: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	responseBody, _ := io.ReadAll(io.LimitReader(resp.Body, avsErrorBodyMaxBytes))

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("publish capabilities returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(responseBody)))
	}

	return nil
}

func runCapabilities(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "sync" {
		return errors.New("usage: alexa-harness capabilities sync --yes")
	}

	fs := flag.NewFlagSet("capabilities sync", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	confirmed := fs.Bool("yes", false, "confirm updating this device's published AVS capabilities")

	if err := parseCommandFlags(fs, args[1:]); err != nil {
		return err
	}

	if !*confirmed {
		return errors.New("publishing capabilities requires --yes")
	}

	stateDir := stateDirectory(*stateDirFlag)

	credentials, err := loadSavedCredentials(stateDir)
	if err != nil {
		return err
	}

	regionName := credentials.Region
	if regionName == "" {
		regionName = defaultHarnessRegion
	}

	region, err := parseRegion(regionName)
	if err != nil {
		return err
	}

	if credentials.AccessToken == "" {
		return errors.New("saved credentials have no access token; run refresh or login again")
	}

	if err := syncViewerCapabilities(ctx, region, credentials.AccessToken); err != nil {
		return err
	}

	return writeJSON(os.Stdout, struct {
		Synced     bool   `json:"synced"`
		Region     string `json:"region"`
		Viewer     bool   `json:"liveViewCapability"`
		RTCSC      bool   `json:"rtcSessionControllerCapability"`
		MobilePush bool   `json:"mobilePushCapability"`
	}{
		Synced:     true,
		Region:     string(region),
		Viewer:     true,
		RTCSC:      true,
		MobilePush: true,
	})
}
