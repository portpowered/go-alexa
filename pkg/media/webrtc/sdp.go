package webrtc

import (
	"errors"
	"fmt"
	"strings"
)

const (
	mediaKindAudio       = "audio"
	mediaKindVideo       = "video"
	mediaKindApplication = "application"
)

var errInvalidSDP = errors.New("invalid SDP")

// MediaSection describes one m= section in an SDP document.
type MediaSection struct {
	Kind      string
	Direction string
	Port      string
	Protocol  string
	Formats   []string
}

// SDPDescription is a line-preserving summary and parse of an SDP document.
type SDPDescription struct {
	Media              []MediaSection
	BundleGroup        string
	SetupRole          string
	DataChannelPresent bool
}

// DescribeSDP parses the subset of SDP needed to validate Alexa live-view
// offers and answers without exposing media credentials.
func DescribeSDP(raw string) (SDPDescription, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "v=0") {
		return SDPDescription{}, fmt.Errorf("%w: missing v=0", errInvalidSDP)
	}

	if !strings.Contains(trimmed, "\no=") && !strings.Contains(trimmed, "\r\no=") {
		return SDPDescription{}, fmt.Errorf("%w: missing origin", errInvalidSDP)
	}

	description := SDPDescription{}
	lines := splitSDPLines(raw)

	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "m="):
			fields := strings.Fields(strings.TrimPrefix(line, "m="))
			if len(fields) < 3 {
				return SDPDescription{}, fmt.Errorf("%w: malformed media line", errInvalidSDP)
			}

			section := MediaSection{
				Kind:      fields[0],
				Port:      fields[1],
				Protocol:  fields[2],
				Formats:   append([]string(nil), fields[3:]...),
				Direction: "sendrecv",
			}
			description.Media = append(description.Media, section)

			if section.Kind == mediaKindApplication {
				description.DataChannelPresent = true
			}
		case strings.HasPrefix(line, "a=group:BUNDLE "):
			description.BundleGroup = strings.TrimPrefix(line, "a=group:BUNDLE ")
		case strings.HasPrefix(line, "a=setup:"):
			description.SetupRole = strings.TrimPrefix(line, "a=setup:")
		case strings.HasPrefix(line, "a=sendrecv"), strings.HasPrefix(line, "a=sendonly"),
			strings.HasPrefix(line, "a=recvonly"), strings.HasPrefix(line, "a=inactive"):
			if len(description.Media) > 0 {
				description.Media[len(description.Media)-1].Direction = strings.TrimPrefix(strings.SplitN(line, ":", 2)[0], "a=")
			}
		}
	}

	if len(description.Media) == 0 {
		return SDPDescription{}, fmt.Errorf("%w: no media sections", errInvalidSDP)
	}

	return description, nil
}

// ValidateAnswer checks that an answer describes the same ordered media kinds
// as the offer and returns a copy suitable for a viewer peer connection.
func ValidateAnswer(offer, answer string) (SDPDescription, error) {
	offerDescription, err := DescribeSDP(offer)
	if err != nil {
		return SDPDescription{}, err
	}

	answerDescription, err := DescribeSDP(answer)
	if err != nil {
		return SDPDescription{}, err
	}

	if len(offerDescription.Media) != len(answerDescription.Media) {
		return SDPDescription{}, fmt.Errorf("%w: offer has %d media sections but answer has %d",
			errInvalidSDP, len(offerDescription.Media), len(answerDescription.Media))
	}

	for index := range offerDescription.Media {
		if offerDescription.Media[index].Kind != answerDescription.Media[index].Kind {
			return SDPDescription{}, fmt.Errorf("%w: media %d kind mismatch: offer=%s answer=%s",
				errInvalidSDP, index, offerDescription.Media[index].Kind, answerDescription.Media[index].Kind)
		}
	}

	if offerDescription.DataChannelPresent && !answerDescription.DataChannelPresent {
		return SDPDescription{}, fmt.Errorf("%w: answer omitted application data channel", errInvalidSDP)
	}

	return answerDescription, nil
}

// NormalizeAnswer rewrites answer media directions to be compatible with the
// viewer's offer. If the viewer offers recvonly media, an answer that says
// sendrecv is changed to sendonly; the inverse applies to sendonly offers.
func NormalizeAnswer(offer, answer string) (string, error) {
	offerDescription, err := DescribeSDP(offer)
	if err != nil {
		return "", err
	}

	if _, err := ValidateAnswer(offer, answer); err != nil {
		return "", err
	}

	delimiter := "\n"
	if strings.Contains(answer, "\r\n") {
		delimiter = "\r\n"
	}

	trailing := strings.HasSuffix(answer, delimiter)
	lines := strings.Split(strings.TrimSuffix(answer, delimiter), delimiter)
	mediaIndex := -1

	expectedDirections := make(map[int]string, len(offerDescription.Media))
	for index, section := range offerDescription.Media {
		expectedDirections[index] = oppositeDirection(section.Direction)
	}

	for index, line := range lines {
		if strings.HasPrefix(line, "m=") {
			mediaIndex++

			continue
		}

		if mediaIndex < 0 {
			continue
		}

		expected, ok := expectedDirections[mediaIndex]
		if !ok || expected == "" {
			continue
		}

		for _, candidate := range []string{"a=sendrecv", "a=sendonly", "a=recvonly", "a=inactive"} {
			if line == candidate {
				lines[index] = "a=" + expected
				break
			}
		}
	}

	result := strings.Join(lines, delimiter)
	if trailing {
		result += delimiter
	}

	return result, nil
}

func oppositeDirection(direction string) string {
	switch direction {
	case "recvonly":
		return "sendonly"
	case "sendonly":
		return "recvonly"
	case "sendrecv":
		return "sendrecv"
	case "inactive":
		return "inactive"
	default:
		return ""
	}
}

func splitSDPLines(raw string) []string {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	result := make([]string, 0, len(lines))

	for _, line := range lines {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			result = append(result, trimmed)
		}
	}

	return result
}
