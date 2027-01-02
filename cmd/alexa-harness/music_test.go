package main

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/portpowered/go-alexa/pkg/alexaapimodels"
)

func TestProviderConfig(t *testing.T) {
	t.Parallel()

	cases := []struct {
		input        string
		wantProvider alexaapimodels.ProviderID
		wantPhrase   string
		wantErr      bool
	}{
		{input: "", wantProvider: alexaapimodels.ProviderIDAmazon, wantPhrase: defaultMusicPhraseAmazon},
		{input: "amazon", wantProvider: alexaapimodels.ProviderIDAmazon, wantPhrase: defaultMusicPhraseAmazon},
		{input: "TUNEIN", wantProvider: alexaapimodels.ProviderIDTuneIn, wantPhrase: defaultMusicPhraseTuneIn},
		{input: "tune_in", wantProvider: alexaapimodels.ProviderIDTuneIn, wantPhrase: defaultMusicPhraseTuneIn},
		{input: "spotify", wantErr: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.input, func(t *testing.T) {
			t.Parallel()

			provider, phrase, err := providerConfig(testCase.input)
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("providerConfig(%q) succeeded, want error", testCase.input)
				}

				return
			}

			if err != nil || provider != testCase.wantProvider || phrase != testCase.wantPhrase {
				t.Fatalf("providerConfig(%q) = %q, %q, %v", testCase.input, provider, phrase, err)
			}
		})
	}
}

func TestParseHLSPlaylist(t *testing.T) {
	t.Parallel()

	base, err := url.Parse("https://media.example.test/audio/master.m3u8")
	if err != nil {
		t.Fatal(err)
	}

	master := []byte(`#EXTM3U
#EXT-X-STREAM-INF:BANDWIDTH=128000
variant/aac.m3u8
`)
	masterPlaylist, err := parseHLSPlaylist(master, base)
	if err != nil {
		t.Fatal(err)
	}

	if len(masterPlaylist.Variants) != 1 ||
		masterPlaylist.Variants[0] != "https://media.example.test/audio/variant/aac.m3u8" {
		t.Fatalf("unexpected variants: %+v", masterPlaylist.Variants)
	}

	media := []byte(`#EXTM3U
#EXT-X-MAP:URI="init.mp4"
#EXT-X-BYTERANGE:1024@2048
#EXTINF:4.5,
segment-1.ts
#EXTINF:3.0,
https://cdn.example.test/segment-2.ts
#EXT-X-ENDLIST
`)
	mediaURL, err := url.Parse("https://media.example.test/audio/variant/aac.m3u8")
	if err != nil {
		t.Fatal(err)
	}

	mediaPlaylist, err := parseHLSPlaylist(media, mediaURL)
	if err != nil {
		t.Fatal(err)
	}

	if mediaPlaylist.MapURI != "https://media.example.test/audio/variant/init.mp4" ||
		len(mediaPlaylist.Segments) != 2 ||
		!mediaPlaylist.EndList {
		t.Fatalf("unexpected media playlist: %+v", mediaPlaylist)
	}

	first := mediaPlaylist.Segments[0]
	if first.URI != "https://media.example.test/audio/variant/segment-1.ts" ||
		first.Duration != 4500000000 ||
		first.ByteRange == nil || first.ByteRange.Length != 1024 || first.ByteRange.Offset != 2048 {
		t.Fatalf("unexpected first segment: %+v", first)
	}

	if mediaPlaylist.Segments[1].URI != "https://cdn.example.test/segment-2.ts" {
		t.Fatalf("unexpected second segment: %+v", mediaPlaylist.Segments[1])
	}
}

func TestExtractPlaylistURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "plain URL list",
			body: "https://pls.example.test/playlist.pls?url=station\n",
			want: "https://pls.example.test/playlist.pls?url=station",
		},
		{
			name: "PLS playlist",
			body: "[playlist]\nTitle1=Example\nFile1=https://stream.example.test/radio.mp3\nLength1=-1\n",
			want: "https://stream.example.test/radio.mp3",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, ok := extractPlaylistURL([]byte(testCase.body))
			if !ok || got != testCase.want {
				t.Fatalf("extractPlaylistURL() = %q, %v, want %q", got, ok, testCase.want)
			}
		})
	}

	if _, ok := extractPlaylistURL([]byte("not a playlist")); ok {
		t.Fatal("extractPlaylistURL() accepted non-playlist text")
	}
}

func TestMusicHTTPHeadersUnmarshal(t *testing.T) {
	t.Parallel()

	data := []byte(`{
		"all": [{"name": "X-All", "value": "one"}],
		"manifest": {"name": "Authorization", "value": "Bearer synthetic"}
	}`)

	var headers musicHTTPHeaders
	if err := json.Unmarshal(data, &headers); err != nil {
		t.Fatal(err)
	}

	if len(headers["all"]) != 1 || headers["all"][0].Name != "X-All" ||
		len(headers["manifest"]) != 1 || headers["manifest"][0].Name != "Authorization" {
		t.Fatalf("unexpected headers: %+v", headers)
	}
}

func TestIsHLSPlaylist(t *testing.T) {
	t.Parallel()

	if !isHLSPlaylist("application/vnd.apple.mpegurl", []byte("#EXTM3U\n#EXTINF:4,\nsegment.ts\n")) {
		t.Fatal("expected HLS playlist")
	}

	if isHLSPlaylist("audio/x-mpegurl", []byte("https://stream.example.test/radio.mp3\n")) {
		t.Fatal("plain URL list was treated as HLS")
	}
}
