package main

import (
	"context"
	"errors"
	"flag"
	"os"

	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

func syncViewerCapabilities(ctx context.Context, region alexaapimodels.Region, accessToken string) error {
	client, err := newClient(region)
	if err != nil {
		return err
	}

	session, err := client.NewSession(alexa.WithBearerToken(accessToken))
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	return session.PublishViewerCapabilities(ctx, alexa.DefaultViewerCapabilities())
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
