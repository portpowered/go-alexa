// Command alexa-harness is a small local lab for exercising go-alexa against an
// account. Credentials stay in a private, gitignored state directory and are
// never printed by the command.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/portpowered/go-alexa/pkg/alexa"
	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
	alexamodels "github.com/portpowered/go-alexa/pkg/dependencymodels"
)

const (
	defaultStateDir         = ".alexa-harness"
	credentialsFileName     = "credentials.json"
	pendingLoginFileName    = "pending-login.json"
	privateDirectoryMode    = 0o700
	privateFileMode         = 0o600
	requestTimeout          = 30 * time.Second
	defaultWatchMinutes     = 15
	minWatchMinutes         = 4
	maxWatchMinutes         = 1440
	defaultHarnessRegion    = "US"
	deviceSerialLength      = 13
	deviceNamePrefix        = "go-alexa-harness "
	harnessStateDirEnv      = "ALEXA_HARNESS_STATE_DIR"
	errMissingEndpointID    = "endpoint id is required (--id)"
	errConfirmationRequired = "state-changing command requires --yes"
)

var errCredentialsRequired = errors.New("no harness login found; run login start then login finish")

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		writeUsage(os.Stdout)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error

	switch args[0] {
	case "login":
		err = runLogin(ctx, args[1:])
	case "refresh":
		err = runRefresh(ctx, args[1:])
	case "logout":
		err = runLogout(args[1:])
	case "devices":
		err = runDevices(ctx, args[1:])
	case "cameras":
		err = runCameras(ctx, args[1:])
	case "watch":
		err = runWatch(ctx, args[1:])
	case "capabilities":
		err = runCapabilities(ctx, args[1:])
	case "liveview":
		err = runLiveView(ctx, args[1:])
	case "music":
		err = runMusic(ctx, args[1:])
	case "power":
		err = runPower(ctx, args[1:])
	case "brightness":
		err = runBrightness(ctx, args[1:])
	case "lock":
		err = runLock(ctx, args[1:])
	case "color":
		err = runColor(ctx, args[1:])
	case "color-temperature":
		err = runColorTemperature(ctx, args[1:])
	case "temperature":
		err = runTemperature(ctx, args[1:])
	case "rtc-offer":
		err = runRTCOffer(ctx, args[1:])
	case "rtc-disconnect":
		err = runRTCDisconnect(ctx, args[1:])
	default:
		err = fmt.Errorf("unknown command %q; run with help", args[0])
	}

	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 130
		}

		fmt.Fprintf(os.Stderr, "alexa-harness: %s\n", err)

		return 1
	}

	return 0
}

func writeUsage(w io.Writer) {
	fmt.Fprint(w, `alexa-harness — private lab for go-alexa

Usage:
  alexa-harness login start [--region US|EU|JP] [--device-name NAME] [--device-serial ID]
  alexa-harness login finish
  alexa-harness login status
  alexa-harness refresh
  alexa-harness logout

  alexa-harness devices [--include-states] [--json-summary]
  alexa-harness cameras [--include-states]
  alexa-harness watch [--duration-minutes N] [--entity-type Endpoint] [--endpoint-id ID]
  alexa-harness capabilities sync --yes

  alexa-harness liveview --id CAMERA_ID [--duration 20s] [--pan-delta N] [--tilt-delta N] --yes
  alexa-harness music --provider amazon|tunein [--phrase TEXT] [--duration 20s] --yes
  alexa-harness power --id ID --state on|off --yes
  alexa-harness brightness --id ID --value 0-100 --yes
  alexa-harness lock --id ID --state locked|unlocked --yes
  alexa-harness color --id ID --hue 0-360 --saturation 0-1 --brightness 0-1 --yes
  alexa-harness color-temperature --id ID --kelvin 2000-9000 --yes
  alexa-harness color-temperature --id ID --direction increase|decrease --yes
  alexa-harness temperature [--id ID]
  alexa-harness rtc-offer --id ID --sdp-file FILE [--session-id UUID] [--session-domain DOMAIN] --yes
  alexa-harness rtc-disconnect --id ID --session-id UUID [--session-domain DOMAIN] --yes

Credential and pending-login state is stored under .alexa-harness (mode 0700,
files 0600) by default. Set ALEXA_HARNESS_STATE_DIR or --state-dir to override.
Tokens and the CBL private code are never printed.
`)
}

func stateDirectory(flagValue string) string {
	if strings.TrimSpace(flagValue) != "" {
		return flagValue
	}

	if fromEnv := strings.TrimSpace(os.Getenv(harnessStateDirEnv)); fromEnv != "" {
		return fromEnv
	}

	return defaultStateDir
}

func addStateDirFlag(fs *flag.FlagSet) *string {
	return fs.String("state-dir", "", "private harness state directory")
}

func parseCommandFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}

	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	return nil
}

func parseRegion(value string) (alexaapimodels.Region, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "US":
		return alexaapimodels.RegionUS, nil
	case "EU":
		return alexaapimodels.RegionEU, nil
	case "JP":
		return alexaapimodels.RegionJP, nil
	default:
		return "", fmt.Errorf("unsupported region %q; use US, EU, or JP", value)
	}
}

func newClient(region alexaapimodels.Region) (*alexa.Client, error) {
	client, err := alexa.NewClient(
		alexa.WithRegion(region),
		alexa.WithTimeout(requestTimeout),
	)
	if err != nil {
		return nil, fmt.Errorf("create Alexa client: %w", err)
	}

	return client, nil
}

func writeJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("write JSON output: %w", err)
	}

	return nil
}

type savedCredentials struct {
	Region             string                                  `json:"region"`
	AccessToken        string                                  `json:"accessToken"`
	RefreshToken       string                                  `json:"refreshToken"`
	DeviceRegistration alexaapimodels.DeviceRegistrationConfig `json:"deviceRegistration"`
}

type pendingLogin struct {
	Region             string                                  `json:"region"`
	PublicCode         string                                  `json:"publicCode"`
	PrivateCode        string                                  `json:"privateCode"`
	DeviceRegistration alexaapimodels.DeviceRegistrationConfig `json:"deviceRegistration"`
}

func credentialsPath(stateDir string) string {
	return filepath.Join(stateDir, credentialsFileName)
}

func pendingLoginPath(stateDir string) string {
	return filepath.Join(stateDir, pendingLoginFileName)
}

func ensurePrivateDirectory(directory string) error {
	if err := os.MkdirAll(directory, privateDirectoryMode); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}

	if err := os.Chmod(directory, privateDirectoryMode); err != nil {
		return fmt.Errorf("secure state directory: %w", err)
	}

	return nil
}

func writePrivateJSON(path string, value any) error {
	directory := filepath.Dir(path)

	if err := ensurePrivateDirectory(directory); err != nil {
		return err
	}

	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("private state path %s must be a regular file", path)
	}

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect private state file: %w", err)
	}

	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode private state: %w", err)
	}

	data = append(data, '\n')

	temporary, err := os.CreateTemp(directory, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary private state file: %w", err)
	}

	temporaryPath := temporary.Name()

	defer func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}()

	if err := temporary.Chmod(privateFileMode); err != nil {
		return fmt.Errorf("secure temporary private state file: %w", err)
	}

	if _, err := temporary.Write(data); err != nil {
		return fmt.Errorf("write private state: %w", err)
	}

	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync private state: %w", err)
	}

	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close private state: %w", err)
	}

	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace private state file: %w", err)
	}

	return nil
}

func readPrivateJSON(path string, destination any) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("private state path %s must be a regular file", path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read private state: %w", err)
	}

	if err := json.Unmarshal(data, destination); err != nil {
		return fmt.Errorf("decode private state: %w", err)
	}

	return nil
}

func randomDeviceSerial() (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

	limit := big.NewInt(int64(len(alphabet)))
	result := make([]byte, deviceSerialLength)

	for i := range result {
		index, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("generate device serial: %w", err)
		}

		result[i] = alphabet[index.Int64()]
	}

	return string(result), nil
}

func authorizationURL(region alexaapimodels.Region) string {
	switch region {
	case alexaapimodels.RegionEU:
		return "https://www.amazon.co.uk/code"
	case alexaapimodels.RegionJP:
		return "https://www.amazon.co.jp/code"
	default:
		return "https://www.amazon.com/code"
	}
}

func runLogin(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: alexa-harness login start|finish|status")
	}

	switch args[0] {
	case "start":
		return runLoginStart(ctx, args[1:])
	case "finish":
		return runLoginFinish(ctx, args[1:])
	case "status":
		return runLoginStatus(args[1:])
	default:
		return fmt.Errorf("unknown login command %q", args[0])
	}
}

func runLoginStart(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login start", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	regionName := fs.String("region", defaultHarnessRegion, "service region: US, EU, or JP")
	serial := fs.String("device-serial", "", "device serial identifier; generated when omitted")
	name := fs.String("device-name", "", "device name shown in account settings; generated when omitted")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	region, err := parseRegion(*regionName)
	if err != nil {
		return err
	}

	if *serial == "" {
		generated, err := randomDeviceSerial()
		if err != nil {
			return err
		}

		*serial = generated
	}

	deviceName := strings.TrimSpace(*name)
	if deviceName == "" {
		deviceName = deviceNamePrefix + *serial
	}

	client, err := newClient(region)
	if err != nil {
		return err
	}

	config := alexaapimodels.DefaultDeviceRegistrationConfig(*serial, deviceName)

	codePair, err := client.GenerateCodePair(ctx, config)
	if err != nil {
		return fmt.Errorf("generate login code: %w", err)
	}

	stateDir := stateDirectory(*stateDirFlag)
	pending := pendingLogin{
		Region:             string(region),
		PublicCode:         codePair.PublicCode,
		PrivateCode:        codePair.PrivateCode,
		DeviceRegistration: config,
	}

	if err := writePrivateJSON(pendingLoginPath(stateDir), pending); err != nil {
		return err
	}

	return writeJSON(os.Stdout, struct {
		PublicCode       string `json:"publicCode"`
		AuthorizationURL string `json:"authorizationUrl"`
		Next             string `json:"next"`
	}{
		PublicCode:       codePair.PublicCode,
		AuthorizationURL: authorizationURL(region),
		Next:             "approve the code in a browser, then run: alexa-harness login finish",
	})
}

func runLoginFinish(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("login finish", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	stateDir := stateDirectory(*stateDirFlag)

	var pending pendingLogin
	if err := readPrivateJSON(pendingLoginPath(stateDir), &pending); err != nil {
		return fmt.Errorf("read pending login: %w", err)
	}

	region, err := parseRegion(pending.Region)
	if err != nil {
		return err
	}

	client, err := newClient(region)
	if err != nil {
		return err
	}

	registration, err := client.RegisterWithCodePair(
		ctx,
		pending.PublicCode,
		pending.PrivateCode,
		pending.DeviceRegistration,
	)
	if err != nil {
		return fmt.Errorf("register linked device: %w", err)
	}

	if registration.RefreshToken == "" {
		return errors.New("amazon returned no refresh token; run login start again")
	}

	refreshed, err := client.RefreshAccessToken(ctx, alexaapimodels.TokenRefreshRequest{
		RefreshToken: registration.RefreshToken,
		Config:       pending.DeviceRegistration,
	})
	if err != nil {
		return fmt.Errorf("refresh linked access token: %w", err)
	}

	if refreshed.AccessToken == "" {
		return errors.New("amazon returned no access token; run login start again")
	}

	credentials := savedCredentials{
		Region:             string(region),
		AccessToken:        refreshed.AccessToken,
		RefreshToken:       registration.RefreshToken,
		DeviceRegistration: pending.DeviceRegistration,
	}

	if err := writePrivateJSON(credentialsPath(stateDir), credentials); err != nil {
		return err
	}

	_ = os.Remove(pendingLoginPath(stateDir))

	return writeJSON(os.Stdout, struct {
		Linked          bool   `json:"linked"`
		Region          string `json:"region"`
		CredentialsFile string `json:"credentialsFile"`
	}{
		Linked:          true,
		Region:          string(region),
		CredentialsFile: credentialsPath(stateDir),
	})
}

func runLoginStatus(args []string) error {
	fs := flag.NewFlagSet("login status", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	stateDir := stateDirectory(*stateDirFlag)
	credentialsFile := credentialsPath(stateDir)

	status := struct {
		Linked      bool   `json:"linked"`
		Region      string `json:"region,omitempty"`
		Credentials string `json:"credentialsFile"`
		HasPending  bool   `json:"hasPendingLogin"`
		PendingFile string `json:"pendingLoginFile,omitempty"`
	}{
		Credentials: credentialsFile,
	}

	info, err := os.Stat(credentialsFile)
	if err == nil && info.Mode().IsRegular() {
		status.Linked = true

		var credentials savedCredentials
		if decodeErr := readPrivateJSON(credentialsFile, &credentials); decodeErr == nil {
			status.Region = credentials.Region
		}
	}

	if pendingInfo, pendingErr := os.Stat(pendingLoginPath(stateDir)); pendingErr == nil && pendingInfo.Mode().IsRegular() {
		status.HasPending = true
		status.PendingFile = pendingLoginPath(stateDir)
	}

	return writeJSON(os.Stdout, status)
}

func loadSavedCredentials(stateDir string) (savedCredentials, error) {
	var credentials savedCredentials

	if err := readPrivateJSON(credentialsPath(stateDir), &credentials); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return savedCredentials{}, errCredentialsRequired
		}

		return savedCredentials{}, fmt.Errorf("read saved credentials: %w", err)
	}

	return credentials, nil
}

func loadSession(stateDir string) (*alexa.Client, *alexa.Session, savedCredentials, error) {
	credentials, err := loadSavedCredentials(stateDir)
	if err != nil {
		return nil, nil, savedCredentials{}, err
	}

	regionName := credentials.Region
	if regionName == "" {
		regionName = defaultHarnessRegion
	}

	region, err := parseRegion(regionName)
	if err != nil {
		return nil, nil, savedCredentials{}, err
	}

	client, err := newClient(region)
	if err != nil {
		return nil, nil, savedCredentials{}, err
	}

	if credentials.AccessToken == "" {
		return nil, nil, savedCredentials{}, errors.New("saved credentials have no access token; run refresh or login again")
	}

	session, err := client.NewSession(alexa.WithBearerToken(credentials.AccessToken))
	if err != nil {
		return nil, nil, savedCredentials{}, fmt.Errorf("create Alexa session: %w", err)
	}

	return client, session, credentials, nil
}

func runRefresh(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("refresh", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)

	if err := parseCommandFlags(fs, args); err != nil {
		return err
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

	if credentials.RefreshToken == "" {
		return errors.New("saved credentials have no refresh token; run login start")
	}

	if credentials.DeviceRegistration.DeviceSerial == "" {
		return errors.New("saved credentials have no device registration; run login start")
	}

	client, err := newClient(region)
	if err != nil {
		return err
	}

	refreshed, err := client.RefreshAccessToken(ctx, alexaapimodels.TokenRefreshRequest{
		RefreshToken: credentials.RefreshToken,
		Config:       credentials.DeviceRegistration,
	})
	if err != nil {
		return fmt.Errorf("refresh access token: %w", err)
	}

	if refreshed.AccessToken == "" {
		return errors.New("amazon returned no access token")
	}

	credentials.Region = string(region)
	credentials.AccessToken = refreshed.AccessToken

	if err := writePrivateJSON(credentialsPath(stateDir), credentials); err != nil {
		return err
	}

	return writeJSON(os.Stdout, struct {
		Refreshed       bool   `json:"refreshed"`
		CredentialsFile string `json:"credentialsFile"`
	}{
		Refreshed:       true,
		CredentialsFile: credentialsPath(stateDir),
	})
}

func runLogout(args []string) error {
	fs := flag.NewFlagSet("logout", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	stateDir := stateDirectory(*stateDirFlag)

	credentialsFile := credentialsPath(stateDir)
	pendingFile := pendingLoginPath(stateDir)

	credentialsRemoved := false
	if err := os.Remove(credentialsFile); err == nil {
		credentialsRemoved = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove credentials: %w", err)
	}

	pendingRemoved := false
	if err := os.Remove(pendingFile); err == nil {
		pendingRemoved = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove pending login: %w", err)
	}

	return writeJSON(os.Stdout, struct {
		CredentialsRemoved bool `json:"credentialsRemoved"`
		PendingRemoved     bool `json:"pendingRemoved"`
	}{
		CredentialsRemoved: credentialsRemoved,
		PendingRemoved:     pendingRemoved,
	})
}

type featureSummary struct {
	Name       string                           `json:"name"`
	Instance   string                           `json:"instance,omitempty"`
	Operations []string                         `json:"operations,omitempty"`
	Properties []alexaapimodels.FeatureProperty `json:"properties,omitempty"`
}

type endpointSummary struct {
	ID              string           `json:"id"`
	EndpointID      string           `json:"endpointId,omitempty"`
	Name            string           `json:"name,omitempty"`
	Manufacturer    string           `json:"manufacturer,omitempty"`
	DisplayCategory string           `json:"displayCategory,omitempty"`
	IsCamera        bool             `json:"isCamera,omitempty"`
	HasRTCSession   bool             `json:"hasRTCSession,omitempty"`
	HasSnapshot     bool             `json:"hasSnapshot,omitempty"`
	Features        []featureSummary `json:"features,omitempty"`
}

func summarizeEndpoint(endpoint *alexaapimodels.Endpoint) endpointSummary {
	if endpoint == nil {
		return endpointSummary{}
	}

	summary := endpointSummary{
		ID:              endpoint.ID,
		EndpointID:      endpoint.EndpointID,
		DisplayCategory: string(endpoint.DisplayCategories.Primary),
	}

	if summary.ID == "" {
		summary.ID = endpoint.EndpointID
	}

	if endpoint.FriendlyName != nil {
		summary.Name = endpoint.FriendlyName.Value
	}

	if endpoint.Manufacturer != nil {
		summary.Manufacturer = endpoint.Manufacturer.Value
	}

	for _, feature := range endpoint.Features {
		operations := make([]string, 0, len(feature.Operations))
		for _, operation := range feature.Operations {
			operations = append(operations, operation.Name)
		}

		properties := append([]alexaapimodels.FeatureProperty(nil), feature.Properties...)

		summary.Features = append(summary.Features, featureSummary{
			Name:       string(feature.Name),
			Instance:   feature.Instance,
			Operations: operations,
			Properties: properties,
		})

		switch feature.Name {
		case alexaapimodels.FeatureNameRTCSession:
			summary.HasRTCSession = true
		case alexaapimodels.FeatureName("snapshot"):
			summary.HasSnapshot = true
		}
	}

	summary.IsCamera = summary.DisplayCategory == string(alexaapimodels.EndpointDisplayCategoryCamera) ||
		summary.DisplayCategory == string(alexaapimodels.EndpointDisplayCategoryDoorbell) ||
		summary.HasRTCSession || summary.HasSnapshot

	return summary
}

func listEndpointSummaries(ctx context.Context, session *alexa.Session, includeStates bool) ([]endpointSummary, []*alexaapimodels.Endpoint, error) {
	response, err := session.ListEndpoints(ctx, alexaapimodels.EndpointQuery{
		EndpointIDs:   nil,
		IncludeFields: &alexaapimodels.EndpointIncludeFields{Features: true, Properties: includeStates},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("list endpoints: %w", err)
	}

	endpoints := response.Results
	if endpoints == nil {
		endpoints = []*alexaapimodels.Endpoint{}
	}

	summaries := make([]endpointSummary, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if endpoint != nil {
			summaries = append(summaries, summarizeEndpoint(endpoint))
		}
	}

	return summaries, endpoints, nil
}

func runDevices(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	includeStates := fs.Bool("include-states", true, "include current property values")
	jsonSummary := fs.Bool("json-summary", true, "output compact endpoint summaries (currently always JSON)")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	_ = jsonSummary

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	summaries, _, err := listEndpointSummaries(ctx, session, *includeStates)
	if err != nil {
		return err
	}

	return writeJSON(os.Stdout, summaries)
}

func runCameras(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("cameras", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	includeStates := fs.Bool("include-states", true, "include current property values")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	summaries, _, err := listEndpointSummaries(ctx, session, *includeStates)
	if err != nil {
		return err
	}

	cameras := make([]endpointSummary, 0)
	for _, summary := range summaries {
		if summary.IsCamera {
			cameras = append(cameras, summary)
		}
	}

	return writeJSON(os.Stdout, cameras)
}

func runWatch(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	durationMinutes := fs.Int("duration-minutes", defaultWatchMinutes, "subscription duration in minutes")
	entityType := fs.String("entity-type", string(alexaapimodels.EntityTypeEndpoint), "entity type to subscribe to")
	endpointID := fs.String("endpoint-id", "", "only print events for this endpoint")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if *durationMinutes < minWatchMinutes || *durationMinutes > maxWatchMinutes {
		return fmt.Errorf("--duration-minutes must be between %d and %d", minWatchMinutes, maxWatchMinutes)
	}

	if strings.TrimSpace(*entityType) == "" {
		return errors.New("--entity-type must not be empty")
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	subscription, err := session.Subscribe(ctx, alexaapimodels.SubscribeRequest{
		Entities:          []alexaapimodels.SubscribeEntity{{EntityType: alexaapimodels.EntityType(strings.TrimSpace(*entityType))}},
		DurationInMinutes: *durationMinutes,
	})
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}

	if len(subscription.Errors) > 0 {
		return fmt.Errorf("subscription rejected: %s", subscription.Errors[0].Message)
	}

	if err := writeJSON(os.Stdout, struct {
		Subscribed        bool   `json:"subscribed"`
		EntityType        string `json:"entityType"`
		DurationInMinutes int    `json:"durationMinutes"`
	}{
		Subscribed:        true,
		EntityType:        strings.TrimSpace(*entityType),
		DurationInMinutes: *durationMinutes,
	}); err != nil {
		return err
	}

	listenCtx, cancel := context.WithTimeout(ctx, time.Duration(*durationMinutes)*time.Minute)
	defer cancel()

	connection, err := session.ConnectEvents(listenCtx)
	if err != nil {
		return fmt.Errorf("connect event stream: %w", err)
	}

	defer func() { _ = connection.Close() }()

	go func() {
		<-listenCtx.Done()
		_ = connection.Close()
	}()

	for {
		event, receiveErr := connection.Receive()
		if receiveErr != nil {
			if listenCtx.Err() != nil {
				if ctx.Err() != nil {
					return fmt.Errorf("watch cancelled: %w", ctx.Err())
				}

				return nil
			}

			return fmt.Errorf("receive event: %w", receiveErr)
		}

		if *endpointID != "" && event.EndpointID != *endpointID {
			continue
		}

		if err := writeJSON(os.Stdout, struct {
			ReceivedAt time.Time             `json:"receivedAt"`
			Event      *alexaapimodels.Event `json:"event"`
		}{
			ReceivedAt: time.Now().UTC(),
			Event:      event,
		}); err != nil {
			return err
		}
	}
}

func findEndpoint(endpoints []*alexaapimodels.Endpoint, id string) *alexaapimodels.Endpoint {
	for _, endpoint := range endpoints {
		if endpoint != nil && (endpoint.EndpointID == id || endpoint.ID == id) {
			return endpoint
		}
	}

	return nil
}

func runPower(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("power", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "endpoint ID from devices")
	state := fs.String("state", "", "requested power state: on or off")
	confirmed := fs.Bool("yes", false, "confirm the state-changing device operation")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	var operation alexaapimodels.FeatureOperationName

	switch strings.ToLower(strings.TrimSpace(*state)) {
	case "on":
		operation = alexaapimodels.FeatureOperationNameTurnOn
	case "off":
		operation = alexaapimodels.FeatureOperationNameTurnOff
	default:
		return errors.New("--state must be on or off")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !endpoint.HasFeature(alexaapimodels.FeatureNamePower) {
		return fmt.Errorf("endpoint %q does not advertise the power feature", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNamePower,
		Name:      operation,
		Payload:   alexaapimodels.ControlPowerPayload{},
	})
	if err != nil {
		return fmt.Errorf("control power: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

func supportsFeatureOperation(endpoint *alexaapimodels.Endpoint, featureName alexaapimodels.FeatureName, operationName string) bool {
	for _, feature := range endpoint.Features {
		if feature.Name != featureName {
			continue
		}

		for _, operation := range feature.Operations {
			if operation.Name == operationName {
				return true
			}
		}
	}

	return false
}

func runBrightness(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet(string(alexamodels.FeatureNameBrightness), flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "endpoint ID from devices")
	value := fs.Int(alexamodels.PayloadKeyValue, -1, "brightness value from 0 to 100")
	confirmed := fs.Bool("yes", false, "confirm the state-changing device operation")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if *value < 0 || *value > 100 {
		return errors.New("--value is required and must be between 0 and 100")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !supportsFeatureOperation(endpoint, alexaapimodels.FeatureNameBrightness, string(alexaapimodels.FeatureOperationNameSetBrightness)) {
		return fmt.Errorf("endpoint %q does not advertise brightness/setBrightness", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameBrightness,
		Name:      alexaapimodels.FeatureOperationNameSetBrightness,
		Payload:   alexaapimodels.ControlBrightnessSetPayload{Brightness: *value},
	})
	if err != nil {
		return fmt.Errorf("control brightness: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

func runLock(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet(string(alexamodels.FeatureNameLock), flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "endpoint ID from devices")
	state := fs.String("state", "", "requested lock state: locked or unlocked")
	confirmed := fs.Bool("yes", false, "confirm the state-changing lock operation")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	var requested string

	switch strings.ToLower(strings.TrimSpace(*state)) {
	case "locked":
		requested = string(alexamodels.LockStateValueLocked)
	case "unlocked":
		requested = string(alexamodels.LockStateValueUnlocked)
	default:
		return errors.New("--state must be locked or unlocked")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !endpoint.HasFeature(alexaapimodels.FeatureNameLock) {
		return fmt.Errorf("endpoint %q does not advertise the lock feature", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameLock,
		Name:      alexaapimodels.FeatureOperationNameSetLockState,
		Payload:   alexaapimodels.ControlLockPayload{State: requested},
	})
	if err != nil {
		return fmt.Errorf("control lock: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

func runColor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet(string(alexamodels.FeatureNameColor), flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "endpoint ID from devices")
	hue := fs.Float64("hue", -1, "hue value from 0 to 360")
	saturation := fs.Float64("saturation", 1, "saturation value from 0 to 1")
	brightness := fs.Float64(string(alexamodels.FeatureNameBrightness), 1, "brightness value from 0 to 1")
	confirmed := fs.Bool("yes", false, "confirm the state-changing device operation")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if *hue < 0 || *hue > 360 {
		return errors.New("--hue is required and must be between 0 and 360")
	}

	if *saturation < 0 || *saturation > 1 {
		return errors.New("--saturation must be between 0 and 1")
	}

	if *brightness < 0 || *brightness > 1 {
		return errors.New("--brightness must be between 0 and 1")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !supportsFeatureOperation(endpoint, alexaapimodels.FeatureNameColor, string(alexaapimodels.FeatureOperationNameSetColor)) {
		return fmt.Errorf("endpoint %q does not advertise color/setColor", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameColor,
		Name:      alexaapimodels.FeatureOperationNameSetColor,
		Payload: alexaapimodels.ControlColorPayload{
			Hue:        *hue,
			Saturation: *saturation,
			Brightness: *brightness,
		},
	})
	if err != nil {
		return fmt.Errorf("control color: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

func runColorTemperature(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("color-temperature", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "endpoint ID from devices")
	kelvin := fs.Int("kelvin", 0, "absolute color temperature in Kelvin (1000-10000)")
	direction := fs.String("direction", "", "relative adjustment: increase or decrease")
	confirmed := fs.Bool("yes", false, "confirm the state-changing device operation")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if *kelvin != 0 && strings.TrimSpace(*direction) != "" {
		return errors.New("use either --kelvin or --direction, not both")
	}

	if *kelvin != 0 && (*kelvin < 1000 || *kelvin > 10000) {
		return errors.New("--kelvin must be between 1000 and 10000")
	}

	if *kelvin == 0 && strings.TrimSpace(*direction) == "" {
		return errors.New("either --kelvin or --direction increase|decrease is required")
	}

	var (
		operation alexaapimodels.FeatureOperationName
		payload   any
	)

	switch strings.ToLower(strings.TrimSpace(*direction)) {
	case "":
		operation = alexaapimodels.FeatureOperationNameSetColorTemperature
		payload = alexaapimodels.ControlColorTemperatureSetPayload{ColorTemperature: *kelvin}
	case "increase":
		operation = alexaapimodels.FeatureOperationNameIncreasColorTemperature
		payload = alexaapimodels.ControlColorTemperatureAdjustPayload{Increase: true}
	case "decrease":
		operation = alexaapimodels.FeatureOperationNameDecreaseColorTemperature
		payload = alexaapimodels.ControlColorTemperatureAdjustPayload{Increase: false}
	default:
		return errors.New("--direction must be increase or decrease")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !supportsFeatureOperation(endpoint, alexaapimodels.FeatureNameColorTemperature, string(operation)) {
		return fmt.Errorf("endpoint %q does not advertise colorTemperature/%s", *endpointID, operation)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameColorTemperature,
		Name:      operation,
		Payload:   payload,
	})
	if err != nil {
		return fmt.Errorf("control color temperature: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("endpoint control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

type temperatureReading struct {
	EndpointID       string   `json:"endpointId"`
	Name             string   `json:"name,omitempty"`
	PropertyType     string   `json:"propertyType,omitempty"`
	Accuracy         string   `json:"accuracy,omitempty"`
	TimeOfSample     string   `json:"timeOfSample,omitempty"`
	TimeOfLastChange string   `json:"timeOfLastChange,omitempty"`
	Value            *float64 `json:"value,omitempty"`
	Scale            string   `json:"scale,omitempty"`
	Error            string   `json:"error,omitempty"`
}

func runTemperature(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("temperature", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "only print this endpoint's temperature sensor")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, true)
	if err != nil {
		return err
	}

	readings := make([]temperatureReading, 0)
	for _, endpoint := range endpoints {
		if endpoint == nil {
			continue
		}

		id := endpoint.EndpointID
		if id == "" {
			id = endpoint.ID
		}

		if strings.TrimSpace(*endpointID) != "" && id != *endpointID && endpoint.ID != *endpointID {
			continue
		}

		name := ""
		if endpoint.FriendlyName != nil {
			name = endpoint.FriendlyName.Value
		}

		for _, feature := range endpoint.Features {
			if feature.Name != alexaapimodels.FeatureNameTemperatureSensor {
				continue
			}

			for _, property := range feature.Properties {
				reading := temperatureReading{
					EndpointID:       id,
					Name:             name,
					PropertyType:     property.Type,
					Accuracy:         property.Accuracy,
					TimeOfSample:     property.TimeOfSample,
					TimeOfLastChange: property.TimeOfLastChange,
				}

				if property.Error != nil {
					reading.Error = property.Error.Type
				}

				if property.StateValue != nil {
					data, marshalErr := json.Marshal(property.StateValue)
					if marshalErr == nil {
						var state struct {
							Value *float64 `json:"value"`
							Scale string   `json:"scale"`
						}
						if json.Unmarshal(data, &state) == nil {
							reading.Value = state.Value
							reading.Scale = state.Scale
						}
					}
				}

				readings = append(readings, reading)
			}
		}
	}

	return writeJSON(os.Stdout, readings)
}

func runRTCOffer(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rtc-offer", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "camera endpoint ID")
	sdpFile := fs.String("sdp-file", "", "file containing a complete SDP offer")
	sessionID := fs.String("session-id", "", "session UUID; generated when omitted")
	sessionDomain := fs.String("session-domain", "", "RTC session domain (often empty)")
	confirmed := fs.Bool("yes", false, "confirm starting an RTC session")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	if strings.TrimSpace(*sdpFile) == "" {
		return errors.New("--sdp-file is required")
	}

	sdpBytes, err := os.ReadFile(*sdpFile)
	if err != nil {
		return fmt.Errorf("read SDP offer: %w", err)
	}

	sdp := strings.TrimSpace(string(sdpBytes))
	if sdp == "" {
		return errors.New("SDP offer file is empty")
	}

	if strings.TrimSpace(*sessionID) == "" {
		*sessionID = uuid.NewString()
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !supportsFeatureOperation(endpoint, alexaapimodels.FeatureNameRTCSession, string(alexaapimodels.FeatureOperationNameInitiateSessionWithOffer)) {
		return fmt.Errorf("endpoint %q does not advertise rtcSession/initiateSessionWithOffer", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameRTCSession,
		Name:      alexaapimodels.FeatureOperationNameInitiateSessionWithOffer,
		Payload: alexaapimodels.ControlRTCSessionOfferPayload{
			SessionID:     *sessionID,
			SessionDomain: *sessionDomain,
			SDP:           sdp,
		},
	})
	if err != nil {
		return fmt.Errorf("start RTC session: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("RTC session control returned errors: %s", response.Errors[0].Message)
	}

	return nil
}

func runRTCDisconnect(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("rtc-disconnect", flag.ContinueOnError)
	stateDirFlag := addStateDirFlag(fs)
	endpointID := fs.String("id", "", "camera endpoint ID")
	sessionID := fs.String("session-id", "", "RTC session UUID")
	sessionDomain := fs.String("session-domain", "", "RTC session domain")
	confirmed := fs.Bool("yes", false, "confirm disconnecting the RTC session")

	if err := parseCommandFlags(fs, args); err != nil {
		return err
	}

	if strings.TrimSpace(*endpointID) == "" {
		return errors.New(errMissingEndpointID)
	}

	if strings.TrimSpace(*sessionID) == "" {
		return errors.New("--session-id is required")
	}

	if !*confirmed {
		return errors.New(errConfirmationRequired)
	}

	stateDir := stateDirectory(*stateDirFlag)
	_, session, _, err := loadSession(stateDir)
	if err != nil {
		return err
	}

	defer func() { _ = session.Close() }()

	_, endpoints, err := listEndpointSummaries(ctx, session, false)
	if err != nil {
		return err
	}

	endpoint := findEndpoint(endpoints, *endpointID)
	if endpoint == nil {
		return fmt.Errorf("endpoint %q was not found", *endpointID)
	}

	if !supportsFeatureOperation(endpoint, alexaapimodels.FeatureNameRTCSession, string(alexaapimodels.FeatureOperationNameDisconnectSession)) {
		return fmt.Errorf("endpoint %q does not advertise rtcSession/disconnectSession", *endpointID)
	}

	response, err := session.Control(ctx, alexaapimodels.ControlRequest{
		Target:    endpoint,
		Namespace: alexaapimodels.FeatureNameRTCSession,
		Name:      alexaapimodels.FeatureOperationNameDisconnectSession,
		Payload: alexaapimodels.ControlRTCSessionDisconnectPayload{
			SessionID:     *sessionID,
			SessionDomain: *sessionDomain,
		},
	})
	if err != nil {
		return fmt.Errorf("disconnect RTC session: %w", err)
	}

	if err := writeJSON(os.Stdout, response); err != nil {
		return err
	}

	if len(response.Errors) > 0 {
		return fmt.Errorf("RTC session disconnect returned errors: %s", response.Errors[0].Message)
	}

	return nil
}
