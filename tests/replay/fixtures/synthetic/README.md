# Synthetic Alexa replay pairs

These files are hand-authored test scenarios frozen from explicit synthetic inputs. They are **not** captured Amazon traffic or proof of current provider behavior.

- `alexa-rest.json`: 18 dispatched REST routes, including both registration modes and all eight media command variants (26 ordered pairs).
- `alexa-graphql.json`: all seven generated GraphQL documents sent through the GraphQL HTTP route.
- `alexa-sensor-states.json`: public `Session.ListEndpoints` selected state reads
  for motion/contact detection, unknown and future values, null/missing values,
  a property error, and the value-only illuminance shape. Expected requests are
  frozen copies of the reviewed query with explicit selected-read variables.
  Detection fields and the known enum values follow the dated
  [live schema snapshot](../../../../pkg/schemas/graphql/snapshots/README.md).
  The future enum value and response variations are synthetic robustness cases,
  not observed provider responses. Illuminance has no `scale` field in that
  snapshot; its fixture deliberately adds no unit.
- `alexa-aqm-discovery.json`: public `Session.ListEndpoints` discovery with an
  empty generic endpoint result, a dedicated air-quality monitor response, then
  empty REST metadata. The exact GraphQL selection and synthetic response
  exercise preservation of range names, units, bounds, precision and presets.
  The selection validates against the dated live schema; the example metadata
  and fallback result are synthetic, not captured device discovery.
- `alexa-accepted-values.json`: public `Session.ListEndpoints` discovery of a
  garage door, a blind, a vacuum, a fan, an alarm panel and two cameras, one of
  which lists no video operation, and instances that are described twice. The accepted values
  come from the feature configuration, from the legacy capability description,
  or from both. Capability descriptions follow the examples in Amazon's public
  device interface documentation; every value is synthetic. The expected result
  is `pkg/alexa/testdata/accepted_values.golden.json`.
- `alexa-property-errors.json`: two public selected-state reads cover all 31
  explicitly selected property variants, first with null errors and then with
  distinct provider errors. Color, color temperature, setpoint and humidity
  retain returned values alongside their errors. This schema-shaped union
  matrix uses one synthetic feature to exercise projection; it is not an
  observed device profile. All selected error fields exist in the dated live
  schema snapshot. The requests match the complete frozen operation document.
- `alexa-events.json`: ordered stream-open response with a directive frame, then the initial keepalive ping and response.
- `alexa-events-http2.json`: the same stream and ping through the pinned HTTP/2 codec over `net.Pipe`, including its default user-agent header. This tests connection injection and application framing without network access.
- `alexa-avs.json`: a public `Session.SendEvent` POST with a synthetic multipart metadata body and synchronous `StartLiveView`/`InitiateSession` directives, followed by `Session.PublishViewerCapabilities` PUT to the capability store. The payloads are synthetic projections of the verified probe shapes; they are not captured Amazon traffic.
- `alexa-webrtc.json`: synthetic SDP answer normalization and live-view PTZ data-channel JSON mapping cases consumed by `pkg/media/webrtc` replay tests. The SDP and identifiers are fixed synthetic values.

Each pair records method, origin, escaped path, the complete query multimap (including repeated values), full request headers and body, response status, headers, and body. The replay transport compares the request before returning its paired response and asserts complete consumption. All IDs, timestamps, and credential strings in these examples are fixed, visibly synthetic values; exact matching is their rule. No volatile field is skipped. If future fixtures require variable fields, add an explicit format or decoded-meaning matcher for that field, test a malformed value, and record the rule in this note before using the fixture. Never add real token or cookie values.

The OpenAPI `openAuthorizationPage` operation is a caller-facing URL for browser navigation. The library does not dispatch it, so it has no outbound HTTP pair. Existing `pkg/alexa/testdata` JSON files remain response-only model examples and do not count toward this replay inventory.

## CBL failure cases

`alexa-cbl-errors.json` contains hand-authored responses for pending, expired,
denied, invalid-device, duplicate-device-name, malformed, and unknown CBL failures.
The duplicate-name case models the HTTP 400 `DuplicateDeviceName` classification
observed during an authorized Port OS login on 2026-10-10. Its payload and
identities are synthetic; it is not a captured wire trace. Invalid name and
prefixed serial cases are synthetic examples of metadata rejection, not live
evidence that Amazon rejects precisely those inputs. Their requests match exact
fixed identities and profile fields. They verify public error types and ensure
provider diagnostic fields do not reach error messages.
