//nolint:dupl // Table-driven tests have similar structures by design
package notification

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testTelegramShoutrrrURL is a Shoutrrr Telegram URL reused across photo-send tests.
const testTelegramShoutrrrURL = "telegram://testtoken@telegram?chats=-1001234567890"

// telegramRequest captures a single API call received by the mock server.
type telegramRequest struct {
	path   string
	values map[string]string
}

// telegramAPIHandler is a reusable mock for the Telegram Bot API.
type telegramAPIHandler struct {
	t            *testing.T
	requests     []telegramRequest
	statusCode   int
	responseBody string
}

func newTelegramAPIHandler(t *testing.T) *telegramAPIHandler {
	t.Helper()
	return &telegramAPIHandler{
		t:            t,
		statusCode:   http.StatusOK,
		responseBody: `{"ok":true,"result":{"message_id":1}}`,
	}
}

func (h *telegramAPIHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	assert.NoError(h.t, err)

	vals := make(map[string]string)
	for pair := range strings.SplitSeq(string(body), "&") {
		if pair == "" {
			continue
		}
		kv := strings.SplitN(pair, "=", 2)
		if len(kv) == 2 {
			key, _ := url.QueryUnescape(kv[0])
			val, _ := url.QueryUnescape(kv[1])
			vals[key] = val
		}
	}
	h.requests = append(h.requests, telegramRequest{path: r.URL.Path, values: vals})
	w.WriteHeader(h.statusCode)
	_, _ = w.Write([]byte(h.responseBody))
}

// newShoutrrrProviderWithTelegramServer creates a ShoutrrrProvider with its
// telegramAPIBase set to the given server URL, for testing photo sending.
func newShoutrrrProviderWithTelegramServer(serverURL, shoutrrrURL string) *ShoutrrrProvider {
	p := NewShoutrrrProvider("test", true, []string{shoutrrrURL}, nil, 5*time.Second)
	p.telegramAPIBase = serverURL
	return p
}

func TestParseTelegramShoutrrrURLs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		urls      []string
		wantLen   int
		wantToken string
		wantChat  string
	}{
		{
			name:      "single chat",
			urls:      []string{"telegram://mytoken123@telegram?chats=-100111222333"},
			wantLen:   1,
			wantToken: "mytoken123",
			wantChat:  "-100111222333",
		},
		{
			name:      "real bot token with colon",
			urls:      []string{"telegram://123456789:AAFfGGhh@telegram?chats=-100111222333"},
			wantLen:   1,
			wantToken: "123456789:AAFfGGhh",
			wantChat:  "-100111222333",
		},
		{
			name:    "multiple chats in one URL",
			urls:    []string{"telegram://tok@telegram?chats=-100111,-100222"},
			wantLen: 2,
		},
		{
			name:    "non-telegram URL ignored",
			urls:    []string{"slack://webhook/token"},
			wantLen: 0,
		},
		{
			name:    "mixed telegram and other",
			urls:    []string{"slack://webhook/token", "telegram://tok@telegram?chats=-111"},
			wantLen: 1,
		},
		{
			name:    "empty urls",
			urls:    nil,
			wantLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			chats := parseTelegramShoutrrrURLs(tt.urls)
			assert.Len(t, chats, tt.wantLen)
			if tt.wantToken != "" && len(chats) > 0 {
				assert.Equal(t, tt.wantToken, chats[0].token)
				assert.Equal(t, tt.wantChat, chats[0].chatID)
			}
		})
	}
}

func TestBuildTelegramCaption(t *testing.T) {
	t.Parallel()

	t.Run("full metadata", func(t *testing.T) {
		t.Parallel()
		n := &Notification{
			Title:   "Northern Cardinal",
			Message: "First detection with 87% confidence",
			Metadata: map[string]any{
				"bg_detection_url": "http://localhost:8080/ui/detections/42",
			},
		}
		caption := buildTelegramCaption(n, "")
		assert.Contains(t, caption, "<b>Northern Cardinal</b>")
		assert.Contains(t, caption, "First detection")
		assert.Contains(t, caption, "View detection")
		assert.Contains(t, caption, "http://localhost:8080/ui/detections/42")
	})

	t.Run("model before link with escaped HTML and character budget", func(t *testing.T) {
		t.Parallel()
		const modelName = "Perch <V2> & custom"
		const suffix = "\nModel: Perch &lt;V2&gt; &amp; custom\n<a href=\"https://example.com/detection/42\">View detection</a>"
		for _, message := range []string{"Detected", "", strings.Repeat("鳥", telegramCaptionMaxChars)} {
			n := &Notification{
				Title: "Bird", Message: message,
				Metadata: map[string]any{"bg_model_name": modelName, "bg_detection_url": "https://example.com/detection/42"},
			}
			caption := buildTelegramCaption(n, "")
			assert.True(t, strings.HasSuffix(caption, suffix), "caption: %s", caption)
			assert.LessOrEqual(t, visibleCaptionLen(caption), telegramCaptionMaxChars)
			if message == "Detected" {
				assert.Equal(t, "<b>Bird</b>\nDetected"+suffix, caption)
			}
		}
	})

	t.Run("no detection URL", func(t *testing.T) {
		t.Parallel()
		n := &Notification{
			Title:    "Test Bird",
			Message:  "Detected",
			Metadata: map[string]any{},
		}
		caption := buildTelegramCaption(n, "")
		assert.Contains(t, caption, "<b>Test Bird</b>")
		assert.NotContains(t, caption, "View detection")
		assert.NotContains(t, caption, "Model:")
	})

	t.Run("html special chars escaped", func(t *testing.T) {
		t.Parallel()
		n := &Notification{
			Title:    "Bird & Stuff <test>",
			Message:  "Seen at <location>",
			Metadata: map[string]any{},
		}
		caption := buildTelegramCaption(n, "")
		assert.Contains(t, caption, "&amp;")
		assert.Contains(t, caption, "&lt;")
		assert.Contains(t, caption, "&gt;")
		assert.NotContains(t, caption, "<location>")
	})

	t.Run("image URL stripped from message when photo is sent", func(t *testing.T) {
		t.Parallel()
		imgURL := "https://static.avicommons.org/norcar-12345-320.jpg"
		n := &Notification{
			Title:    "Northern Cardinal",
			Message:  "Detected with 92% confidence\n" + imgURL,
			Metadata: map[string]any{},
		}
		caption := buildTelegramCaption(n, imgURL)
		assert.NotContains(t, caption, imgURL)
		assert.Contains(t, caption, "Detected with 92% confidence")
	})

	t.Run("long caption truncated", func(t *testing.T) {
		t.Parallel()
		n := &Notification{
			Title:    strings.Repeat("A", 600),
			Message:  strings.Repeat("B", 600),
			Metadata: map[string]any{},
		}
		caption := buildTelegramCaption(n, "")
		assert.Equal(t, telegramCaptionMaxChars, visibleCaptionLen(caption))
		assert.True(t, strings.HasSuffix(caption, "B…"))
	})

	t.Run("long title is bounded and keeps the link", func(t *testing.T) {
		t.Parallel()
		caption := buildTelegramCaption(&Notification{
			Title: strings.Repeat("A", 2000), Message: "x",
			Metadata: map[string]any{"bg_detection_url": "https://example.com/1"},
		}, "")
		assert.LessOrEqual(t, visibleCaptionLen(caption), telegramCaptionMaxChars)
		assert.True(t, strings.HasSuffix(caption, "…</b>\n<a href=\"https://example.com/1\">View detection</a>"))
	})

	t.Run("markup escapes and link target do not consume the limit", func(t *testing.T) {
		t.Parallel()
		body := strings.Repeat("鳥", 500) + strings.Repeat("&", 400)
		caption := buildTelegramCaption(&Notification{
			Title: "Bird", Message: body,
			Metadata: map[string]any{"bg_detection_url": "https://example.com/" + strings.Repeat("p", 1500)},
		}, "")
		assert.Contains(t, html.UnescapeString(caption), body)
	})

	t.Run("truncation never splits an entity", func(t *testing.T) {
		t.Parallel()
		for prefix := range 12 {
			caption := buildTelegramCaption(&Notification{
				Title: "Bird", Message: strings.Repeat("x", prefix) + strings.Repeat("&<", 1000),
			}, "")
			assert.LessOrEqual(t, visibleCaptionLen(caption), telegramCaptionMaxChars)
			assert.Regexp(t, `(&amp;|&lt;)…$`, caption)
		}
	})

	t.Run("astral characters count once", func(t *testing.T) {
		t.Parallel()
		body := strings.Repeat("🐦", 1000)
		caption := buildTelegramCaption(&Notification{Title: "Bird", Message: body}, "")
		assert.Equal(t, "<b>Bird</b>\n"+body, caption)
	})

	t.Run("invalid UTF-8 is repaired", func(t *testing.T) {
		t.Parallel()
		for _, size := range []int{5, 1100} {
			caption := buildTelegramCaption(&Notification{
				Title: "Bi\xffrd", Message: "\xff" + strings.Repeat("x", size),
				Metadata: map[string]any{"bg_detection_url": "https://example.com/\xff"},
			}, "")
			assert.True(t, utf8.ValidString(caption))
		}
	})

	t.Run("empty title emits no bold wrapper", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Detected", buildTelegramCaption(&Notification{Message: "Detected"}, ""))
	})
}

var captionTagRe = regexp.MustCompile(`<[^>]*>`)

// visibleCaptionLen measures a caption the way Telegram does: tags removed and
// entities decoded, in characters.
func visibleCaptionLen(caption string) int {
	return utf8.RuneCountInString(html.UnescapeString(captionTagRe.ReplaceAllString(caption, "")))
}

func TestExtractPublicImageURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		metadata map[string]any
		want     string
	}{
		{
			name:     "AviCommons URL returned",
			metadata: map[string]any{"bg_image_url": "https://static.avicommons.org/norcar-123-320.jpg"},
			want:     "https://static.avicommons.org/norcar-123-320.jpg",
		},
		{
			name:     "external HTTPS URL passed through",
			metadata: map[string]any{"bg_image_url": "https://example.com/bird.jpg"},
			want:     "https://example.com/bird.jpg",
		},
		{
			name:     "localhost URL rejected",
			metadata: map[string]any{"bg_image_url": "https://localhost:8080/img.jpg"},
			want:     "",
		},
		{
			name:     "http URL rejected",
			metadata: map[string]any{"bg_image_url": "http://example.com/bird.jpg"},
			want:     "",
		},
		{
			name:     "loopback IP rejected",
			metadata: map[string]any{"bg_image_url": "https://127.0.0.1/img.jpg"},
			want:     "",
		},
		{
			name:     "private RFC1918 IP rejected",
			metadata: map[string]any{"bg_image_url": "https://192.168.1.10/img.jpg"},
			want:     "",
		},
		{
			name:     "private 10.x.x.x IP rejected",
			metadata: map[string]any{"bg_image_url": "https://10.0.0.1/img.jpg"},
			want:     "",
		},
		{
			name:     "link-local IP rejected",
			metadata: map[string]any{"bg_image_url": "https://169.254.169.254/latest/meta-data/"},
			want:     "",
		},
		{
			name:     "IPv6 loopback rejected",
			metadata: map[string]any{"bg_image_url": "https://[::1]/img.jpg"},
			want:     "",
		},
		{
			name:     "trailing-dot localhost rejected",
			metadata: map[string]any{"bg_image_url": "https://localhost./img.jpg"},
			want:     "",
		},
		{
			name:     "trailing-dot loopback IP rejected",
			metadata: map[string]any{"bg_image_url": "https://127.0.0.1./img.jpg"},
			want:     "",
		},
		{
			name:     "uppercase HTTP scheme rejected",
			metadata: map[string]any{"bg_image_url": "HTTP://example.com/bird.jpg"},
			want:     "",
		},
		{
			name:     "empty host rejected",
			metadata: map[string]any{"bg_image_url": "https:///img.jpg"},
			want:     "",
		},
		{
			// https so the scheme check passes and the localhost host check does the rejecting,
			// exercising the SSRF filter against the real internal media-proxy URL shape.
			name:     "https proxy URL rejected via host check",
			metadata: map[string]any{"bg_image_url": "https://localhost:8080/api/v2/media/species-image?scientific_name=Turdus"},
			want:     "",
		},
		{
			name:     "missing key returns empty",
			metadata: map[string]any{},
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			n := &Notification{Metadata: tt.metadata}
			got := extractPublicImageURL(n)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestShoutrrrProvider_SendPhoto_WithTelegramURL(t *testing.T) {
	t.Parallel()
	handler := newTelegramAPIHandler(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	shoutrrrURL := testTelegramShoutrrrURL
	p := newShoutrrrProviderWithTelegramServer(srv.URL, shoutrrrURL)

	n := &Notification{
		Title:   "Spotted Flycatcher",
		Message: "Detected with 81% confidence",
		Type:    TypeDetection,
		Metadata: map[string]any{
			"bg_image_url":     "https://static.avicommons.org/spofly-12345-320.jpg",
			"bg_detection_url": "http://birdnet.local/ui/detections/7",
		},
	}

	err := p.sendTelegramPhotos(t.Context(), n, extractPublicImageURL(n))
	require.NoError(t, err)
	require.Len(t, handler.requests, 1)

	req := handler.requests[0]
	assert.Contains(t, req.path, "/sendPhoto")
	assert.Contains(t, req.values["photo"], "spofly-12345")
	assert.Equal(t, "-1001234567890", req.values["chat_id"])
	assert.Equal(t, "HTML", req.values["parse_mode"])
	assert.Contains(t, req.values["caption"], "Spotted")
}

// largeSendPhotoSuccessResponse returns a realistic Telegram sendPhoto success
// response — a full Message object with a multi-size photo array and caption
// entities — whose JSON exceeds the historical 1 KB error-body cap, as real responses do.
func largeSendPhotoSuccessResponse() string {
	fileID := strings.Repeat("A", 120) // real file_ids are long base64-ish blobs
	uniqueID := strings.Repeat("B", 24)
	photo := func(w, h, size int) string {
		return fmt.Sprintf(`{"file_id":%q,"file_unique_id":%q,"file_size":%d,"width":%d,"height":%d}`,
			fileID, uniqueID, size, w, h)
	}
	return fmt.Sprintf(`{"ok":true,"result":{"message_id":12345,"from":{"id":987654321,"is_bot":true,`+
		`"first_name":"BirdNET Bot","username":"birdnet_bot"},"chat":{"id":-1001234567890,`+
		`"title":"Bird Alerts","type":"channel"},"date":1782681595,"photo":[%s,%s,%s,%s],`+
		`"caption":"Northern Cardinal","caption_entities":[{"offset":0,"length":16,"type":"bold"}]}}`,
		photo(90, 51, 1234), photo(320, 180, 12345), photo(800, 450, 45678), photo(1280, 720, 98765))
}

// TestShoutrrrProvider_SendPhoto_LargeSuccessResponse is a regression test for the
// duplicate-notification bug: a delivered sendPhoto (HTTP 200) whose success body
// exceeds 1 KB was truncated by the error-body read cap, so json.Unmarshal failed
// and the photo was misread as a failure — triggering a second, text delivery.
func TestShoutrrrProvider_SendPhoto_LargeSuccessResponse(t *testing.T) {
	t.Parallel()
	const legacyErrorBodyMaxBytes = 1024
	body := largeSendPhotoSuccessResponse()
	require.Greater(t, len(body), legacyErrorBodyMaxBytes, "test body must exceed the old 1 KB cap to be a valid regression test")

	handler := newTelegramAPIHandler(t)
	handler.responseBody = body
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	shoutrrrURL := testTelegramShoutrrrURL
	p := newShoutrrrProviderWithTelegramServer(srv.URL, shoutrrrURL)

	n := &Notification{
		Title:    "Northern Cardinal",
		Message:  "Detected with 92% confidence",
		Type:     TypeDetection,
		Metadata: map[string]any{"bg_image_url": "https://static.avicommons.org/norcar-12345-320.jpg"},
	}

	err := p.sendTelegramPhotos(t.Context(), n, extractPublicImageURL(n))
	require.NoError(t, err, "a delivered photo with a >1 KB success body must not be reported as an error")
	require.Len(t, handler.requests, 1)
}

// TestShoutrrrProvider_PhotoFailure_NoTelegramTextFallback verifies that when the
// Telegram photo send fails, Send returns the photo error and does NOT fall back
// to the full Shoutrrr router (which includes the telegram:// URL). Re-sending as
// text there would duplicate the message on Telegram — the exact reported bug.
func TestShoutrrrProvider_PhotoFailure_NoTelegramTextFallback(t *testing.T) {
	t.Parallel()
	handler := newTelegramAPIHandler(t)
	handler.statusCode = http.StatusBadRequest // sendPhoto rejected (non-retryable)
	handler.responseBody = `{"ok":false,"description":"Bad Request: wrong file identifier"}`
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	shoutrrrURL := testTelegramShoutrrrURL
	p := newShoutrrrProviderWithTelegramServer(srv.URL, shoutrrrURL)
	// s.sender is deliberately left nil (ValidateConfig not called): if Send wrongly
	// fell back to the Shoutrrr router, it would surface a "sender not initialized"
	// error instead of the photo error — a clear signal the fallback was taken.

	n := &Notification{
		Title:    "Spotted Flycatcher",
		Message:  "Detected with 81% confidence",
		Type:     TypeDetection,
		Metadata: map[string]any{"bg_image_url": "https://static.avicommons.org/spofly-12345-320.jpg"},
	}

	err := p.Send(t.Context(), n)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "not initialized",
		"Send must not fall back to the telegram-inclusive Shoutrrr router on photo failure")
	assert.Contains(t, err.Error(), "wrong file identifier",
		"error should surface Telegram's description to aid troubleshooting")
	require.Len(t, handler.requests, 1, "only the sendPhoto attempt should reach Telegram; no text fallback")
	assert.Contains(t, handler.requests[0].path, "/sendPhoto")
}

func TestShoutrrrProvider_NewShoutrrrProvider_ParsesTelegramURLs(t *testing.T) {
	t.Parallel()

	t.Run("telegram URL populates telegramChats", func(t *testing.T) {
		t.Parallel()
		p := NewShoutrrrProvider("test", true, []string{"telegram://mytoken@telegram?chats=-100111"}, nil, 0)
		require.Len(t, p.telegramChats, 1)
		assert.Equal(t, "mytoken", p.telegramChats[0].token)
		assert.Equal(t, "-100111", p.telegramChats[0].chatID)
		assert.NotNil(t, p.telegramClient)
	})

	t.Run("non-telegram URL leaves telegramChats nil", func(t *testing.T) {
		t.Parallel()
		p := NewShoutrrrProvider("test", true, []string{"slack://webhook/token"}, nil, 0)
		assert.Nil(t, p.telegramChats)
		assert.Nil(t, p.telegramClient)
	})

	t.Run("multiple chats from single URL", func(t *testing.T) {
		t.Parallel()
		p := NewShoutrrrProvider("test", true, []string{"telegram://tok@telegram?chats=-100111,-100222"}, nil, 0)
		assert.Len(t, p.telegramChats, 2)
	})
}

func TestTelegramResponse_JSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input string
		ok    bool
		desc  string
	}{
		{name: "success", input: `{"ok":true,"result":{"message_id":1}}`, ok: true, desc: ""},
		{name: "failure", input: `{"ok":false,"description":"Unauthorized"}`, ok: false, desc: "Unauthorized"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var resp telegramResponse
			err := json.Unmarshal([]byte(tt.input), &resp)
			require.NoError(t, err)
			assert.Equal(t, tt.ok, resp.OK)
			assert.Equal(t, tt.desc, resp.Description)
		})
	}
}

func TestBuildTelegramCaption_TruncationBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("never splits an HTML entity", func(t *testing.T) {
		t.Parallel()
		for pad := range len("&amp;") {
			n := &Notification{Title: "t", Message: strings.Repeat("x", pad) + strings.Repeat("&", telegramCaptionMaxChars)}
			caption := buildTelegramCaption(n, "")
			assert.LessOrEqual(t, visibleCaptionLen(caption), telegramCaptionMaxChars)
			assert.True(t, strings.HasSuffix(caption, "&amp;…"), "pad %d", pad)
		}
	})

	t.Run("oversized title is capped and model line dropped", func(t *testing.T) {
		t.Parallel()
		n := &Notification{
			Title:    strings.Repeat("&", telegramCaptionMaxChars),
			Metadata: map[string]any{"bg_model_name": "BirdNET 2.4"},
		}
		caption := buildTelegramCaption(n, "")
		assert.LessOrEqual(t, visibleCaptionLen(caption), telegramCaptionMaxChars)
		assert.True(t, strings.HasSuffix(caption, "</b>"))
		assert.NotContains(t, caption, "Model:")
	})
}
