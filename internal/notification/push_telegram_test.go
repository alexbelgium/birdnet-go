//nolint:dupl // Table-driven tests have similar structures by design
package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tphakala/birdnet-go/internal/errors"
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
	mu           sync.Mutex // the chats are sent to at once
	requests     []telegramRequest
	statusCode   int
	responseBody string
	// answer, when set, overrides statusCode and responseBody per request.
	answer func(method string, values map[string]string) (status int, body string)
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
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requests = append(h.requests, telegramRequest{path: r.URL.Path, values: vals})
	status, response := h.statusCode, h.responseBody
	if h.answer != nil {
		status, response = h.answer(path.Base(r.URL.Path), vals)
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(response))
}

// newShoutrrrProviderWithTelegramServer creates a ShoutrrrProvider with its
// telegramAPIBase set to the given server URL, for testing photo sending.
func newShoutrrrProviderWithTelegramServer(serverURL, shoutrrrURL string) *ShoutrrrProvider {
	p := NewShoutrrrProvider("test", true, []string{shoutrrrURL}, nil, 5*time.Second)
	p.telegramAPIBase = serverURL
	return p
}

func TestTelegramPhotoUsesProviderTimeout(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	p := NewShoutrrrProvider("test", true, []string{"telegram://token@telegram?chats=-100"}, nil, 50*time.Millisecond)
	p.telegramAPIBase = server.URL
	n := NewNotification(TypeDetection, PriorityHigh, "Title", "Body")
	n.Metadata = map[string]any{"bg_image_url": "https://example.com/bird.jpg"}

	// The dispatcher's deadline is longer than the provider's timeout.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := p.Send(ctx, n)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, ctx.Err(), "the provider timeout must end the request, not the caller's deadline")
}

func TestTelegramPhotoStalledChatDoesNotBlockOthers(t *testing.T) {
	t.Parallel()
	const stalledChat, healthyChat = "-100", "-200"
	release := make(chan struct{})
	var healthy atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("chat_id") == stalledChat {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		healthy.Add(1)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	p := NewShoutrrrProvider("test", true, []string{"telegram://token@telegram?chats=" + stalledChat + "," + healthyChat}, nil, time.Minute)
	p.telegramAPIBase = server.URL
	n := NewNotification(TypeDetection, PriorityHigh, "Title", "Body")
	n.Metadata = map[string]any{"bg_image_url": "https://example.com/bird.jpg"}

	// The dispatcher's deadline, shorter than the provider's timeout.
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	err := p.Send(ctx, n)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, int32(1), healthy.Load(), "the healthy chat must get its photo")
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

	err := p.Send(t.Context(), n)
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

	err := p.Send(t.Context(), n)
	require.NoError(t, err, "a delivered photo with a >1 KB success body must not be reported as an error")
	require.Len(t, handler.requests, 1)
}

const (
	telegramOK        = `{"ok":true,"result":{"message_id":1}}`
	telegramBadImage  = `{"ok":false,"description":"Bad Request: wrong file identifier"}`
	telegramThrottled = `{"ok":false,"description":"Too Many Requests"}`
)

// photoNotification is a detection that takes the Telegram photo path.
func photoNotification() *Notification {
	return &Notification{
		ID:       "notification-1",
		Title:    "Spotted Flycatcher",
		Message:  "Detected with 81% confidence",
		Type:     TypeDetection,
		Metadata: map[string]any{"bg_image_url": "https://static.avicommons.org/spofly-12345-320.jpg"},
	}
}

// calls lists the requests the mock received as "method chat", by chat: the chats
// are sent to at once, so only the order within one chat is fixed.
func (h *telegramAPIHandler) calls() []string {
	calls := make([]string, 0, len(h.requests))
	for _, r := range h.requests {
		calls = append(calls, path.Base(r.path)+" "+r.values["chat_id"])
	}
	slices.SortStableFunc(calls, func(a, b string) int {
		_, chatA, _ := strings.Cut(a, " ")
		_, chatB, _ := strings.Cut(b, " ")
		return strings.Compare(chatA, chatB)
	})
	return calls
}

// newTelegramPhotoTest returns a provider for the URL and the mock it talks to.
func newTelegramPhotoTest(t *testing.T, shoutrrrURL string) (*ShoutrrrProvider, *telegramAPIHandler) {
	t.Helper()
	handler := newTelegramAPIHandler(t)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return newShoutrrrProviderWithTelegramServer(srv.URL, shoutrrrURL), handler
}

// TestShoutrrrProvider_PhotoRefused_SendsText verifies that a chat Telegram refuses
// the photo for gets the text, and only that chat: re-sending to the others would
// duplicate their message.
func TestShoutrrrProvider_PhotoRefused_SendsText(t *testing.T) {
	t.Parallel()
	p, handler := newTelegramPhotoTest(t, "telegram://tok@telegram?chats=-1,-2:7&notification=no")
	handler.answer = func(method string, values map[string]string) (status int, body string) {
		if method == "sendPhoto" && values["chat_id"] == "-2" {
			return http.StatusBadRequest, telegramBadImage
		}
		return http.StatusOK, telegramOK
	}

	require.NoError(t, p.Send(t.Context(), photoNotification()))
	assert.Equal(t, []string{"sendPhoto -1", "sendPhoto -2", "sendMessage -2"}, handler.calls())
	i := slices.IndexFunc(handler.requests, func(r telegramRequest) bool { return path.Base(r.path) == "sendMessage" })
	require.GreaterOrEqual(t, i, 0)
	text := handler.requests[i].values
	assert.Contains(t, text["text"], "Spotted Flycatcher")
	assert.Equal(t, "HTML", text["parse_mode"])
	assert.Equal(t, "7", text["message_thread_id"])
	assert.Equal(t, "true", text["disable_notification"])
}

// TestShoutrrrProvider_PhotoRefused_TextRefusedToo covers a chat that accepts
// nothing: the error is final and carries Telegram's reason.
func TestShoutrrrProvider_PhotoRefused_TextRefusedToo(t *testing.T) {
	t.Parallel()
	p, handler := newTelegramPhotoTest(t, testTelegramShoutrrrURL)
	handler.statusCode = http.StatusBadRequest
	handler.responseBody = `{"ok":false,"description":"Bad Request: chat not found"}`

	err := p.Send(t.Context(), photoNotification())
	require.ErrorContains(t, err, "chat not found")
	assert.False(t, isRetryableSendError(err))
	assert.Len(t, handler.requests, 2)
}

// TestShoutrrrProvider_PhotoRetry_OnlyFailedChats verifies that a retry repeats
// neither the chats that got the message nor the ones that failed for good.
func TestShoutrrrProvider_PhotoRetry_OnlyFailedChats(t *testing.T) {
	t.Parallel()
	p, handler := newTelegramPhotoTest(t, "telegram://tok@telegram?chats=-1,-2,-3")
	throttled := true
	handler.answer = func(_ string, values map[string]string) (status int, body string) {
		switch {
		case values["chat_id"] == "-1":
			return http.StatusForbidden, `{"ok":false,"description":"Forbidden: bot was kicked"}`
		case values["chat_id"] == "-3" && throttled:
			return http.StatusTooManyRequests, telegramThrottled
		default:
			return http.StatusOK, telegramOK
		}
	}
	n := photoNotification()

	err := p.Send(t.Context(), n)
	assert.True(t, isRetryableSendError(err), "the throttled chat must be retried despite the final failure of another")
	assert.Equal(t, []string{"sendPhoto -1", "sendMessage -1", "sendPhoto -2", "sendPhoto -3"}, handler.calls())

	handler.requests, throttled = nil, false
	err = p.Send(t.Context(), n)
	assert.Equal(t, []string{"sendPhoto -3"}, handler.calls())
	require.ErrorContains(t, err, "bot was kicked", "the final failure must still be reported")
	assert.False(t, isRetryableSendError(err))
	assert.Empty(t, p.photoRetries.pending, "a finished notification must not be remembered")
}

// TestTelegramRetryState_DoesNotResendAfterARedirect pins that a service whose message
// may have been delivered is not sent to again when a chat has to be retried.
func TestTelegramRetryState_DoesNotResendAfterARedirect(t *testing.T) {
	t.Parallel()
	redirected := &url.Error{Op: http.MethodPost, URL: testPushWebhookURL, Err: errors.NewStd(shoutrrrRedirectRefused + ": other host")}
	throttled := errors.NewStd("throttled")
	var serviceSends, chatSends int
	sends := []func() error{
		func() error { serviceSends++; return redirected },
		func() error { chatSends++; return throttled },
	}
	var state telegramRetryState

	require.ErrorIs(t, state.run("notification", sends), throttled)
	require.ErrorIs(t, state.run("notification", sends), throttled)

	assert.Equal(t, 1, serviceSends)
	assert.Equal(t, 2, chatSends)
}

func TestTelegramRetryState_DropsAbandonedNotifications(t *testing.T) {
	t.Parallel()
	state := telegramRetryState{pending: map[string]telegramRetryEntry{
		"abandoned": {at: time.Now().Add(-2 * telegramRetryRetention)},
	}}
	state.keep("current", map[int]error{0: nil})
	assert.Len(t, state.pending, 1)
	assert.Contains(t, state.pending, "current")
}

func TestParseTelegramShoutrrrURLs_Options(t *testing.T) {
	t.Parallel()
	chats := parseTelegramShoutrrrURLs([]string{
		"telegram://tok@telegram?channels=-100:42,@birds:nest&notification=No&apiurl=http://bot.lan/",
	})
	assert.Equal(t, []parsedTelegramChat{
		{token: "tok", chatID: "-100", threadID: "42", silent: true, apiBase: "http://bot.lan"},
		{token: "tok", chatID: "@birds:nest", silent: true, apiBase: "http://bot.lan"},
	}, chats)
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
