# Subscriptions, push events, and live view implementation plan

Status: implemented in the reusable SDK (`pkg/alexa`, `pkg/alexaapimodels`, `pkg/media/webrtc`, `api/avs.yaml`) and exercised by the private harness. The schema and wire models are generated from `api/avs.yaml`; paired synthetic replay tests cover AVS event POSTs, capability publication, LiveViewController/RTCSC mapping, SDP answer normalization, and PTZ data-channel JSON.

## Goals

1. Receive smart-home state changes (for example light power changes) over the same realtime path the Alexa mobile app uses.
2. Understand and implement the full Ring camera live-view path used by the APK:
   - `Alexa.Camera.LiveViewController` control events/directives
   - `Alexa.RTCSessionController` (RTCSC) signaling
   - WebRTC media and the `live-view-data-channel`
3. Provide a local harness for safe, explicit experiments against a real account:
   - code-based login with private on-disk credentials
   - endpoint and camera inventory
   - event subscription/listening
   - explicit state-changing commands
   - staged camera/live-view probes

## Verified APK findings

### 1. State subscriptions and realtime delivery

There are two distinct mechanisms in the APK:

#### A. FCM/DMPS mobile notifications

These are for mobile push notifications, not endpoint state subscriptions.

- Native registration:
  - `POST /api/mobilepushnotifications/registerWithDMPS?sif_profile=dmps`
  - `POST /api/mobilepushnotifications/unregisterWithDMPS`
  - `POST /api/mobilepushnotifications/setpermission`
  - Registration body includes `platform: "FIREBASE"`, `deviceId` (DSN), `deviceToken`, optional `messageEncryption: {"standard":"RSA_2048","publicKey":"..."}`, optional `personId`.
- Firebase receiver:
  - `FirebaseMessageHandler` → `FirebaseCloudMessagingService` → `MessagingHandler`
  - Data payload is under `payload`/`ADMPayload`.
  - Message JSON contains base64 `message`, optional `crypto` (`scheme:encrypted-session-key`), and optional `dict`.
  - `DefaultMessageCrypto` RSA-decrypts the session key and then symmetric-decrypts the message.
  - Flattened message keys include `key`, `schemaType`, `alexaId`, `sender`, `type`, `experimentId`, `publisherContentId`, `expirationTTL`, `deletionTTL`, `uuid`, `importance`, `publisherDetails`.
  - `MessagingHandler` verifies `cidHash`/`alexaId` against SHA-256 of the current identity ID.
  - Receivers: `ApplicationMessagingReceiver` (Android notification), `EventBusMessagingReceiver` (publishes to Android EventBus using bundle key as event type), `DismissNotificationMessagingReceiver` (`alexamobile::dismiss`).

The APK does not use FCM to deliver normal smart-home endpoint entity updates.

#### B. Fuji/Apollo endpoint state path

The devices list/home page uses a normalized GraphQL cache (Fuji/Apollo):

- Initial queries select `EndpointState`/`DevicesState` fragments with `Power { powerStateValue accuracy }`.
- Hooks use `useFujiQuery`:
  - `useDevicesChannelEndpointsQuery` uses `LIST_ENDPOINTS_QUERY` with `pollingRate: AUTO` (30 s).
  - Device control rows use `useEndpointState` → `GET_ENDPOINT_STATE` with `pollingRate: HIGH` (10 s), `fetchPolicy: network-only`.
  - `useDeviceState` uses `DEVICES_STATE_QUERY` with `AUTO`, `cache-and-network`.
- Poll intervals: `HIGH=10s`, `LOW/AUTO=30s`, `3_MIN=180s`, `15_MIN=900s`, `NONE=disabled`. Polling is skipped while backgrounded/inactive.

Realtime updates are AVS directives carried on the HTTP/2 connection:

1. The app advertises `Alexa.Mobile.Push` 1.1 with `supportedEventFormats: [{"name":"smarthome-events","version":1}]`.
2. `AlexaMobilePushCapabilityServiceAgentV2` handles:
   - `Alexa.Mobile.Push/RenderUpdate`
   - `Alexa.Presence/PresenceSnapshot`
   - `Ring.SceneUpdate/Notify`
3. For `RenderUpdate`, it iterates all `renderingUpdates[]`:
   - `route` must be `EventBus:<topic>`, split at the first `:`
   - `resourceMetadata` is a JSON string
   - it publishes an EventBus message with event type `<topic>` and payload `<resourceMetadata>`
4. Fuji entity updates use topic `AlexaMobile::FDAL`.
5. JS side (`EventBusEvents` for `AlexaMobile::FDAL`) registers:
   - `fujiEventListener`
   - `realtimeDirectiveEventListener`
6. `fujiEventListener` requires `FUJI_EVENTS_WEBLAB`:
   - Parses JSON `{timestamp, type, payload}`.
   - `UPDATE_ENTITY`: requires valid timestamp; calls `updateEntity({...payload, date: new Date(timestamp)})`. Payload contains `entity`, `data`, `fragment`, and writes the fragment/data to the Apollo/Fuji cache.
   - `INVALIDATE_ENTITY`: calls `invalidateEntity(payload)`.
   - `INVALIDATE_QUERIES`: additionally requires `FAVORITES_ENDPOINT_REAL_TIME_UPDATE`; expects `payload.queries` and calls `invalidateQueries(payload)`.
   - Power changes arrive as generic `UPDATE_ENTITY` events whose fragment/data includes `Power { powerStateValue }`, not as a dedicated power event type.
7. The only explicit JS GraphQL `subscribe` call is `subscribeToSceneDetection`:
   - mutation `AlexaAppFujiSubscription`
   - `format: GraphQL`
   - `entities: [{entityType:"Endpoint"},{entityType:"SpatialScene"}]`
   - Runs in the Android scene-detection subscription hook with retry/backoff.
8. No separate per-endpoint power subscription API was found in the APK; home/device-list state is a mix of polling and server-pushed `RenderUpdate` events for entities the backend decides to push.

Current SDK gaps for this path:

- `SubscribeRequest`/`SubscribeEntity` only expose `EntityType`; no filter `ids`, `format`, `reset`, `version`, or configurable polling/QoS behavior.
- `ParseEvent`/`parseDirectiveMessage` only reads `renderingUpdates[0]` and requires a known endpoint metric name.
- Unknown or other directive payloads are silently dropped by the HTTP/2 reader, which makes live protocol diagnosis difficult.
- No raw rendering update/invalidation event model or tests for multi-update directives.

### 2. Camera live view, RTCSC, and Blackbird

- `Blackbird` is the newer Ring-focused React Native camera live-view/multiview path.
- `useBlackbirdSupportedEndpointIds` filters endpoints by `manufacturer.value.text === "Ring.com"`.
- `useBlackbirdSupportedEndpointIds` also checks `useAlexaPremiumEntitlementStatus()`, but in this APK the mobile camera provider (`UnifiedCameraLibraryMobileDependencyProvider`) hardcodes `getAlexaEntitlement: () => 'ENTITLED'`. Therefore the premium check is effectively a stub and does not require a premium/Ring subscription on this path.
- Multiview is gated by feature `BlackbirdMultiview`; `MomentsV1` is read by the camera provider; `usePremiumMode()`/`PaidViewContext` is separate UI/multiview camera-count logic.

Control plane and media plane are separate:

1. App sends AVS event `Alexa.Camera.LiveViewController/RequestStartLiveView` over HTTP/2 with:
   ```json
   {
     "sessionType": "SINGLEVIEW | MULTIVIEW",
     "requestId": "uuid",
     "targets": ["amzn1.alexa.endpoint.<uuid>"],
     "deviceRequestStartTime": "timestamp",
     "selectionCriteria": "RECENTLY_ACTIVE (optional)"
   }
   ```
   JS picks `SINGLEVIEW` when `targets.length <= 1`, otherwise `MULTIVIEW`.
2. Cloud responds with `StartLiveView`:
   - `sessionId`, `sessionType`, `role` (`VIEWER`/`CAMERA`), `participants.cameras[].endpointId`, `viewerExperience` (display, audio properties, trigger, timeout), `requestId`, `alexaLatencyMetadata`.
   - App ignores role `CAMERA`.
   - Failure: `RequestStartLiveViewFailed { requestId, error }`.
3. App sends `LiveViewStarted { sessionId, layout? }`.
4. App registers RTCSC app client `"SmartHome-LiveView"`, attaches `RTCSurfaceView`, prepares a session, and on RTCSC `onSessionAvailable` calls `signalReadyForSession(sessionId)` (or receive-only directions without `RECORD_AUDIO` permission). It registers data channel `"live-view-data-channel"`.
5. Cloud and native RTCSC negotiate WebRTC through AVS `Alexa.RTCSessionController` 3.1:
   - Capability agent app identifier `"RTCSessionController"`.
   - Directives: `InitiateSession`, `InitiateSessionWithOffer`, `GenerateAnswerForSession`, `StartPeerConnection`, `UpdateSession`, `UpdateSessionWithOffer`, `UpdatePeerConnection`, `DisconnectSession`, `SessionConnected`, `SessionDisconnected`, `WarmUpMediaStack`.
   - Events: `OfferGeneratedForSession`, `OfferGeneratedForSessionUpdate`, `PeerConnectionUpdated`, `SessionConnected`, `SessionDisconnected`, `InitiateSessionFailed`, `InitiateSessionWithOfferFailed`, `UpdateSessionFailed`, `UpdatePeerConnectionFailed`, each carrying correlation token/session state.
   - Context: namespace `Alexa.RTCSessionController`, name `RTCSessionControllerState`; native RTCSC emits opaque session context via `onRTCSessionContextUpdated`; capability agent stores it in `RtcscContextProvider` and registers it as an AVS context provider.
   - Capability agent maintains `sessionId -> correlationToken`; events without a correlation token are not forwarded; map cleans up on disconnect/failure and stops service when empty.
6. Media is not carried over HTTP/2:
   - Native RTCSC/WebRTC stack handles ICE/DTLS/SRTP (`libjingle_peerconnection_so.so`, `librtcmedia_webrtc_jni.so`, `librtcsc-jni`).
   - RTCSC directive payloads include media streams, ICE servers (`url`, `username`, `credential`), key exchange (`DTLS`/`SDES`), trickle ICE, SDP answer/offer (`format`, `value`).
7. First remote frame sends `Alexa.Camera.LiveViewController/FirstFrameRendered { sessionId, alexaLatencyMetadata, firstFrameLatencyMetadata }`.
   - Legacy `RtcscCameraSessionManager` uses 10 s session-creation timeout, 30 s first-frame timeout, 2 s foreground confirmation wait.
8. Data channel `"live-view-data-channel"` carries PTZ directives (`Alexa.RangeController/AdjustRangeValue`, `Camera.Pan`/`Camera.Tilt`), metrics (`Alexa.Blackbird/Metrics`), and audio state.
9. Stop paths:
   - Cloud `StopLiveView { sessionId, status, description }`; app closes player/view and sends `LiveViewStopped { sessionId }`.
   - Local legacy stop sends `RequestStopLiveView { sessionId }` then RTCSC `disconnectSession(sessionId, USER_TERMINATED_SESSION)`.
   - Newer RN path `NativeLiveViewController.closeSession` → `VideoPlayerPool.closeSession` → `RTCPlaybackManager.release` → RTCSC app-client disconnect; RTCSC emits `SessionDisconnected` and unregisters app client when last session ends.
10. Recording playback uses `Alexa.Camera.RecordingPlaybackController`: `RequestPlaybackSession { requestId }`, then cloud `StartRecordingPlayback { sessionId, requestId }`, plus `ShowRecordingResults`/`ShowCollectionResults`.

GraphQL also exposes `FeatureName.rtcSession` with `initiateSessionWithOffer`/`disconnectSession`, and the existing SDK already implements it (`ControlRTCSessionOfferPayload`, `ControlRTCSessionDisconnectPayload`, `RTCSessionAnswer`). APK JS only uses `FeatureName.RtcSession` for eligibility/classification; the production camera UI uses the AVS LiveViewController + RTCSC path.

Current SDK gaps for this path:

- `HTTP2Connection.Send` is unimplemented; no AVS event sending.
- No request/response event correlation or AVS event envelope model.
- No `Alexa.Camera.LiveViewController` or `Alexa.Camera.RecordingPlaybackController` events/directives.
- No RTCSC capability-agent signaling state machine or context provider.
- No WebRTC peer/media stack or data-channel support.
- Existing GraphQL `rtcSession` path has signaling but no media handling.

### 3. Verified against a real account (including the Ring camera)

The harness was exercised against the user's account and Ring camera (`Upstairs`):

- **State subscription works:** GraphQL `subscribe` with `entityType: Endpoint` + `ConnectEvents` delivered `alexa.endpoint.feature.power/powerstate` and `brightnessState` events for a tested light within about one second of explicit on/off control.
- **GraphQL RTCSession does not work for this Ring camera:** calling `FeatureName.rtcSession/initiateSessionWithOffer` returned `NOT_FOUND: Capability not found`.
- **AVS event publishing works with multipart metadata:** `POST /v20160207/events` with one `metadata` multipart part containing `{ "event": { "header": ..., "payload": ... } }` is accepted. A `System/SynchronizeState` event returns `204 No Content`.
- **Viewer capabilities must be published first:** `PUT https://api.amazonalexa.com/v1/devices/@self/capabilities` must receive `envelopeVersion: "20160207"`, `legacyFlags`, and capabilities including:
  - `Alexa.Camera.LiveViewController` `2.2` with `supportedDisplayModes: ["FULL_SCREEN"]` and `supportedTalkModes: ["PRESS_AND_HOLD"]`
  - `Alexa.RTCSessionController` `3.1`
  - `Alexa.Mobile.Push` `1.1` with `supportedEventFormats: [{"name":"smarthome-events","version":"1.0.0"}]`
  - (the tested working body also included standard `Settings`, `System`, `Speaker`, `SpeechSynthesizer`, `SpeechRecognizer`, `AudioPlayer`, `PlaybackController`, and `InteractionModel`.)
  Without this registration, `RequestStartLiveView` returned `500 INTERNAL_SERVICE_EXCEPTION`. The capability-store path `/v1/devices/@self/capability_store` is not the working endpoint; `/v1/devices/@self/capabilities` is.
- **LiveViewController payload version:** after capability registration, `RequestStartLiveView` with `payloadVersion: "2.2"` returned `200 OK` with directives in the **POST response body**, while `payloadVersion: "1.0"` returned `500 INTERNAL_SERVICE_EXCEPTION`. The POST response contained both:
  - `Alexa.Camera.LiveViewController/StartLiveView`
  - `Alexa.RTCSessionController/InitiateSession`
  The directives were synchronous in the POST response; the harness/SDK must parse directives from both the long-lived GET stream and event POST responses.
- **Viewer RTCSC flow confirmed end-to-end with Pion WebRTC:**
  1. `StartLiveView` → send `LiveViewStarted { sessionId }` (`payloadVersion: "2.2"`), status `204`.
  2. `InitiateSession` provides `sessionId`, `sessionDomain: "SmartHome-LiveView"`, `iceServers`, `keyExchange: "DTLS"`, `trickleICE: false`, and media streams (`audio: SEND_RECEIVE`, `video: RECEIVE_ONLY`, data channel `live-view-data-channel`).
  3. Create peer connection with ICE servers, add receive-only audio/video transceivers and data channel, gather ICE, send `OfferGeneratedForSession` with header correlation token and `payloadVersion: "3.1"` and payload `{ sessionId, sessionDomain, offer: { format: "SDP", value: <offer SDP> } }`.
  4. The event POST response carries `Alexa.RTCSessionController/StartPeerConnection` with an SDP `answer`; applying it reached `ICE connected` and peer-connection `connected` in about 0.5–0.6 s.
  5. Remote tracks arrived: `video/H264` and `audio/opus`; first video RTP arrived about 2 seconds after opening the request and hundreds/thousands of RTP packets followed.
  6. `RequestStartLiveView` target uses the full `amzn1.alexa.endpoint.<uuid>` camera endpoint ID, and the submit timestamp uses RFC3339 milliseconds (`2006-01-02T15:04:05.000Z`).
  7. Local stop sends `RequestStopLiveView { sessionId }` (`payloadVersion: "2.2"`), closes the peer connection, and sends `LiveViewStopped` when the session ends.

### 4. Additional live probes (harness)

- **Color and color-temperature controls:** The SDK already supports `color/setColor` and `colorTemperature/setColorTemperature|increaseColorTemperature|decreaseColorTemperature`; the harness now exposes `color` and `color-temperature` with explicit `--yes`. In the tested account every color-capable endpoint (including `Main room center` from Royal Philips Electronics and the Signify/Hue endpoints) reported `reachability: UNREACHABLE` at test time. `setColor` and `setColorTemperature` requests returned `ENDPOINT_UNREACHABLE` (`TimedOutOnRequest,action=TurnOn`) and produced no state-change events. The event parser already maps `EndpointColor`/`EndpointColorTemperature` rendering updates to `colorState`/`colorTemperatureState`.
- **Temperature sensors:** `temperature` reads current `temperatureSensor` properties from the endpoint state query. Tested values: `Bedroom echo` 20.4 °C, `King bedroom echo dot max` 21.3 °C, `Bedroom speaker` 17 °C, `Nest Thermostat` 72 °F. `cat room` and `First Air Quality Monitor` returned `NOT_FOUND` error properties for temperature. During the live `watch` run, `Bedroom echo` emitted `alexa.endpoint.feature.temperatureSensor/temperatureState` updates (20.2 °C and later 19.9 °C).
- **Live control/state events:** A 5-minute `watch` run (exit 0) collected `alexa.endpoint.feature.power/powerstate` and `alexa.endpoint.feature.brightness/brightnessState` events for targeted `power` off/on and `brightness` 60/100 changes on the reachable `Kitchen light`, including duplicate/intermediate updates within about a second. A targeted `lock` request (`locked`) to the August `frontdoor` lock returned `SUCCESS` but the endpoint remained `UNREACHABLE` with `lockState: UNLOCKED` and emitted no lock event, so the command is accepted asynchronously and cannot be verified without a reachable lock. No doorbell or motion events occurred during the passive watch window for the Ring, August, or Echo endpoints. Color/color-temperature control remained blocked: Philips endpoints returned `ENDPOINT_UNREACHABLE` and Signify/Hue endpoints returned `BRIDGE_UNREACHABLE` (`Bridge 521`).
- **WebRTC data channel and PTZ:** The data channel opens on the tested Ring `Upstairs` camera after attaching Pion callbacks to the locally created `*webrtc.DataChannel`; sending the decompiled PTZ JSON shape works (`ptzDirectivesSent: 2` for pan/tilt). The camera sent no data-channel messages in response, and its endpoint metadata advertises no `range` feature for `Camera.Pan`/`Camera.Tilt`, matching the APK's `usePhysicalPtzSupport` gate, so physical PTZ is not supported by this camera.
- **Five-minute live-view persistence:** A 5-minute `liveview --duration 5m` session on Ring `Upstairs` stayed connected for the full duration: first video RTP at ~2.0 s, 15,925 H.264 video packets and 14,912 Opus audio packets, data channel open, two PTZ directives sent, then explicit `RequestStopLiveView`/`LiveViewStopped` cleanup and clean exit 0.
- **Concurrent downchannel note:** Opening live view while a GraphQL `watch` listener is active caused the older directive stream to receive HTTP/2 `GOAWAY`; run state/subscription watch and live-view probes sequentially. The GraphQL subscription API enforces a minimum `durationInMinutes` of 4.

## Implementation phases

### Phase 0 — Harness and safe credentials (implemented)

Deliverable: `cmd/alexa-harness`.

- Code-based login in two steps:
  - `login start` generates a code pair and stores pending state privately; prints only public code/URL.
  - `login finish` registers, refreshes the token, and writes credentials atomically.
- State directory defaults to `.alexa-harness` (gitignored), mode `0700`; credential/pending files mode `0600`; tokens/private code never printed.
- Commands:
  - `login start|finish|status`, `refresh`, `logout`
  - `devices` (optional states)
  - `cameras` (camera/RTCSession capability inventory)
  - `watch` (GraphQL subscribe + HTTP/2 event listener; optional endpoint filter)
  - `capabilities sync --yes` (publish viewer capabilities for LVC/RTCSC/mobile push)
  - `liveview --id CAMERA_ID [--duration 20s] [--pan-delta N] [--tilt-delta N] --yes` (AVS LiveViewController + RTCSC signaling + Pion WebRTC receive and `live-view-data-channel` diagnostics, with privacy-preserving media stats)
  - `power --id ID --state on|off --yes` (explicit state change)
  - `brightness --id ID --value 0-100 --yes` (explicit brightness change)
  - `lock --id ID --state locked|unlocked --yes` (explicit lock-state change)
  - `color --id ID --hue 0-360 --saturation 0-1 --brightness 0-1 --yes` and `color-temperature --id ID --kelvin K|--direction increase|decrease --yes` (explicit color/color-temperature changes)
  - `temperature [--id ID]` (current temperature-sensor state inventory)
  - `rtc-offer --id ID --sdp-file FILE --yes` and `rtc-disconnect ... --yes` (GraphQL RTCSession probe)
- Use this harness to validate account access and capture real behavior before building larger SDK changes.

Harness live-view results are summarized in section 3 above. The harness currently embeds the AVS event sender, capability publication, RTCSC offer/answer handling, and Pion peer connection; the same pieces still need to be lifted into the SDK packages in Phases 2–4.

### Phase 1 — Subscription and event model extensions

Files: `pkg/alexaapimodels/subscriptions.go`, `pkg/dependencies/graphql/response_converter.go`, `pkg/alexa/client_event.go`, `pkg/alexa/http2.go`, tests/fixtures.

1. Extend `SubscribeRequest`:
   - `Format` (Default/GraphQL; default GraphQL for compatibility)
   - `Reset` (default true), `Version` (default `"2"`), `DurationInMinutes`
   - `SubscribeEntity.IDs []string`
   - Add schema-supported fields (`DurationInMinutes` response, errors).
2. Update `ConvertSubscribeRequest` / `ConvertSubscribeEntities` and tests.
3. Event parsing:
   - Process all `renderingUpdates[]`, not only index 0.
   - Preserve raw directive lines/resources for diagnostics/unknown routes (add an observer/channel or raw receive API).
   - Add Fuji event models:
     - `UPDATE_ENTITY { timestamp, metricName?, entity, data, fragment }`
     - `INVALIDATE_ENTITY`
     - `INVALIDATE_QUERIES { queries[] }`
     - Route `EventBus:AlexaMobile::FDAL`
   - Keep existing typed endpoint events (`Power`, `Brightness`, etc.) and add tests where `UPDATE_ENTITY` payload includes `Power { powerStateValue }`.
4. Add a non-blocking event error/metric path for unsupported event types instead of silently dropping them.
5. Validate with harness:
   - `watch --entity-type Endpoint` with a light endpoint selected.
   - Toggle the device via `power --yes`.
   - Confirm `alexa.endpoint.feature.power/powerstate` event arrives with `powerStateValue`.
   - Attempt subscriptions with `ids: [endpointId]` and check whether the server emits `RenderUpdate` for arbitrary state changes.

Acceptance criteria:

- A GraphQL `subscribe` request can target specific entity IDs.
- All rendering updates in one directive are parsed and emitted.
- Power state events from `EventBus:AlexaMobile::FDAL` are decodable and covered by tests.
- Harness can display received state events in real time.

### Phase 2 — HTTP/2 AVS event send and LiveViewController

Files: `pkg/alexa/http2.go`, new `pkg/alexa/events_send.go`, `pkg/alexaapimodels/liveview.go`, tests/fixtures.

1. Implement bidirectional HTTP/2 event sending:
   - Verified request format: `POST /v20160207/events` with `Authorization: Bearer ...` and one `metadata` multipart part (`Content-Type: application/json`) containing `{ "event": { "header": ..., "payload": ... } }`; no context part is required for these events.
   - Parse directives from **both** the long-lived GET downchannel and the POST response body (`200 OK` with `multipart/related` JSON parts); `204 No Content` means accepted with no immediate directives.
   - Add `HTTP2Connection.Send` and typed `Session.SendEvent`/event builders.
   - Preserve correlation IDs and context; handle event errors/response directives.
2. Add LiveViewController models:
   - Events: `RequestStartLiveView`, `RequestStopLiveView`, `LiveViewStarted`, `LiveViewStopped`, `FirstFrameRendered`.
   - Directives: `StartLiveView`, `StopLiveView`, `CameraConnectionFailed`, `RequestStartLiveViewFailed`.
   - RecordingPlaybackController models as needed.
3. Implement session state:
   - server-generated `sessionId`
   - request/subscription state, target endpoint IDs
   - local state machine: requested → started → ready/first frame → stopped
   - latency metadata and timeouts
4. Harness commands:
   - `liveview request --id ID [--yes]` → sends `RequestStartLiveView` and prints received directives.
   - `liveview stop --session-id ... [--yes]`.
5. Validate against a Ring camera:
   - Verify whether `StartLiveView` directive arrives and whether RTCSC directives arrive next.
   - Log raw directives for protocol refinement.

Acceptance criteria:

- Harness can issue `RequestStartLiveView` and receive the cloud response/error over the same HTTP/2 connection.
- Start/stop events and directives round-trip with session state and latency metadata.
- Tests use synthetic HTTP/2 fixtures; no live tokens in tests.

### Phase 3 — RTCSC signaling state machine

Files: new `pkg/alexa/rtcsc.go`, `pkg/alexaapimodels/rtcsc.go`, tests.

1. Model `Alexa.RTCSessionController` version 3.1:
   - directive/event names and payloads from the APK typed API
   - `sessionId`, `sessionDomain`, `mediaStreams`, `iceServers`, key exchange, trickle ICE, SDP offer/answer
   - error payloads
2. Implement context/state provider:
   - `RTCSessionControllerState` context envelope
   - `sessionId -> correlationToken` map
   - event forwarding only when correlation token exists
   - cleanup on `SessionDisconnected`/failures and service stop semantics
3. Implement state transitions:
   - `InitiateSession` / `InitiateSessionWithOffer` / `GenerateAnswerForSession`
   - `StartPeerConnection` / `UpdateSession` / `UpdateSessionWithOffer` / `UpdatePeerConnection`
   - `DisconnectSession` / `SessionConnected` / `SessionDisconnected` / `WarmUpMediaStack`
4. Add harness/logging of RTCSC directives/events alongside LiveViewController.

Acceptance criteria:

- RTCSC directives are parsed and produce appropriate events/answers/state.
- Correlation token and context are preserved and testable.
- Session teardown clears state and context consistently.

### Phase 4 — WebRTC media plane

Files: new internal package, e.g. `pkg/alexa/webrtc` or `pkg/media/webrtc`, plus harness mode.

1. Use `github.com/pion/webrtc/v4` (validated in the harness); verify dependency/license policy before moving it into SDK packages.
2. Implement peer setup from RTCSC/LiveView:
   - ICE servers/credentials from directives
   - SDP offer/answer parsing and generation
   - DTLS/SRTP media receive; optional audio send/receive
   - remote video track consumption and first-frame signal
3. Data channel:
   - label `"live-view-data-channel"`
   - JSON messages for `Alexa.Blackbird/Metrics`, PTZ `PtzDirectiveContainer`, audio state
4. Harness commands:
   - Implemented as `liveview --id ID [--duration 20s] [--pan-delta N] [--tilt-delta N] --yes`; it runs request → directives → RTCSC → WebRTC negotiation and reports connection, first RTP timing, codecs, packet counts, data-channel state, and any PTZ directives sent without printing tokens, SDP, or ICE credentials.
   - `rtc-offer --id ID --sdp-file FILE --yes` remains for GraphQL `rtcSession` experiments on cameras that expose it.
5. SDK implementation:
   - `Session.SendEvent` posts AVS events over a short-lived session-owned connection; `Session.PublishViewerCapabilities` publishes the viewer document.
   - `Session.OpenEventStream` returns an independent `EventStream` object; `Session.NewLiveViewSession` returns an independent `LiveViewSession` state machine. Neither is stored on the reusable `Client`; each stream/session can be opened and closed independently.
   - `pkg/media/webrtc` maps `RTCSessionInitiate` to Pion configuration, creates non-trickle offers with receive-only audio/video and the live-view data channel, normalizes answers against the offer, sends PTZ JSON, and reports privacy-preserving stats.
   - The WebRTC data channel is created by the viewer with label `live-view-data-channel`; Pion callbacks must be attached to the returned `*webrtc.DataChannel` (not only `PeerConnection.OnDataChannel`, which only fires for peer-created channels).
   - PTZ data-channel messages use the APK's `PtzDirectiveContainer` JSON shape (`{"directive":{"header":{"namespace":"Alexa.RangeController","name":"AdjustRangeValue","instance":"Camera.Pan|Camera.Tilt","payloadVersion":"3",...},"payload":{"rangeValueDelta":N,"rangeValueDeltaDefault":false}}}`).
6. Tests:
   - `TestAVSPairedSyntheticReplay` replays exact `POST /v20160207/events` multipart traffic and `PUT /v1/devices/@self/capabilities` traffic from `tests/replay/fixtures/synthetic/alexa-avs.json`, validating directive mapping and capability publication.
   - `pkg/media/webrtc` replay tests validate SDP extraction/normalization and PTZ JSON from `alexa-webrtc.json`; Pion tests create a real local offer and install a generated remote answer.
   - `TestSessionOwnsIndependentEventStreams` and `TestLiveViewSessionSignalingStateAndIndependentClose` verify independent sessional connections, cleanup, and LiveViewController/RTCSC state transitions.
   - Live camera validation is manual, explicit, and time-limited.

Acceptance criteria:

- Camera `RequestStartLiveView` → `StartLiveView` → RTCSC negotiation → media/data channel is observable.
- First frame produces `FirstFrameRendered` timing metadata.
- Stop closes RTCSC session and data channel cleanly.

### Phase 5 — Hardening and documentation

- Error handling/timeouts/retry policy and rate limits.
- Security: redact tokens/SDP/device identifiers from logs and metrics; never log credential files.
- Docs: protocol reference, supported feature matrix, harness usage, safety notes.
- Replay/fixture tests for all new wire types.

## Security and operating rules

- Credentials are stored only in the harness state directory with `0600` permissions and are excluded by `.gitignore`.
- Public code may be shown; private code, access tokens, refresh tokens, cookies, and SDP credentials must not be printed or committed.
- State-changing commands require explicit `--yes` and should target one endpoint at a time.
- Do not run broad/lock/security commands as part of live-view/state experiments.
- Close sessions and connections cleanly; stop camera sessions explicitly.
- Keep live-service recordings/captures out of `testdata` unless sanitized; use synthetic fixtures in tests.

## Harness runbook

```sh
go run ./cmd/alexa-harness login start
# Approve the public code at https://www.amazon.com/code
go run ./cmd/alexa-harness login finish
go run ./cmd/alexa-harness devices
go run ./cmd/alexa-harness cameras
go run ./cmd/alexa-harness watch --duration-minutes 15 --entity-type Endpoint
go run ./cmd/alexa-harness power --id <ENDPOINT_ID> --state on --yes
go run ./cmd/alexa-harness brightness --id <LIGHT_ENDPOINT_ID> --value 60 --yes
go run ./cmd/alexa-harness lock --id <LOCK_ENDPOINT_ID> --state locked --yes
go run ./cmd/alexa-harness color --id <LIGHT_ENDPOINT_ID> --hue 120 --saturation 1 --brightness 1 --yes
go run ./cmd/alexa-harness color-temperature --id <LIGHT_ENDPOINT_ID> --kelvin 3000 --yes
go run ./cmd/alexa-harness temperature
go run ./cmd/alexa-harness capabilities sync --yes
go run ./cmd/alexa-harness liveview --id <CAMERA_ENDPOINT_ID> --duration 20s --yes
# The GraphQL rtcSession probe is retained for non-Ring cameras that expose the
# operation; it requires an SDP offer file:
go run ./cmd/alexa-harness rtc-offer --id <CAMERA_ENDPOINT_ID> --sdp-file offer.sdp --yes
```

The harness covers login, inventory, state listening, explicit controls, capability publication, and end-to-end Ring camera live view with WebRTC media statistics. Reusable schema-generated models and client/session APIs live in `api/avs.yaml`, `pkg/alexa`, `pkg/alexaapimodels`, and `pkg/media/webrtc`, with paired synthetic replay and SDP tests.
