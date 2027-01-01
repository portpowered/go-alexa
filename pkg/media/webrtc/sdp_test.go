package webrtc

import (
	"strings"
	"testing"
)

const (
	testOfferSDP  = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0 1\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=recvonly\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=recvonly\r\n"
	testAnswerSDP = "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0 1\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=sendrecv\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=sendrecv\r\n"
)

func TestSDPValidationRejectsMalformedAndMismatchedAnswers(t *testing.T) {
	t.Parallel()

	malformed := []string{
		"",
		"s=no-version",
		"v=0\r\ns=-\r\nt=0 0\r\n",
	}
	for _, input := range malformed {
		if _, err := DescribeSDP(input); err == nil {
			t.Fatalf("malformed SDP was accepted: %q", input)
		}
	}

	if _, err := ValidateAnswer(testOfferSDP, "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 96\r\na=sendrecv\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=sendrecv\r\n"); err == nil {
		t.Fatal("reordered media answer was accepted")
	}

	if _, err := ValidateAnswer(testOfferSDP, "v=0\r\no=- 2 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=sendrecv\r\n"); err == nil {
		t.Fatal("short answer was accepted")
	}

	if _, err := ValidateAnswer(testOfferSDP, testAnswerSDP+"a=sendrecv\r\n"); err != nil {
		t.Fatalf("valid answer was rejected: %v", err)
	}
}

func TestNormalizeAnswerPreservesLineEndingsAndRequiresDataAnswer(t *testing.T) {
	t.Parallel()

	offerWithData := testOfferSDP + "m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=sendrecv\r\na=sctp-port:5000\r\n"
	if _, err := ValidateAnswer(offerWithData, testAnswerSDP); err == nil {
		t.Fatal("answer missing the offered application data channel was accepted")
	}

	normalized, err := NormalizeAnswer(testOfferSDP, testAnswerSDP)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(normalized, "a=sendonly\r\n") || strings.Count(normalized, "a=sendonly") != 2 {
		t.Fatalf("directions were not normalized: %q", normalized)
	}

	lfOffer := strings.ReplaceAll(testOfferSDP, "\r\n", "\n")
	lfAnswer := strings.ReplaceAll(testAnswerSDP, "\r\n", "\n")
	lfNormalized, err := NormalizeAnswer(lfOffer, lfAnswer)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(lfNormalized, "\r\n") || strings.Count(lfNormalized, "a=sendonly\n") != 2 {
		t.Fatalf("LF normalization changed line endings: %q", lfNormalized)
	}
}
