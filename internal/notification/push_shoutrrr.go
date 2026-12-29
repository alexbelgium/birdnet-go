package notification

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	shoutrrr "github.com/nicholas-fedor/shoutrrr"
	"github.com/nicholas-fedor/shoutrrr/pkg/format"
	router "github.com/nicholas-fedor/shoutrrr/pkg/router"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/discord"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/slack"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/chat/telegram"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/email/smtp"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/gotify"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/ifttt"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/ntfy"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/push/pushover"
	"github.com/nicholas-fedor/shoutrrr/pkg/services/specialized/generic"
	stypes "github.com/nicholas-fedor/shoutrrr/pkg/types"
	"github.com/nicholas-fedor/shoutrrr/pkg/util/jsonclient"
	"github.com/tphakala/birdnet-go/internal/errors"
	"github.com/tphakala/birdnet-go/internal/httpclient"
	"github.com/tphakala/birdnet-go/internal/privacy"
)

// shoutrrrDefaultTimeout is applied when no per-provider timeout is configured,
// preventing indefinite hangs on unresponsive servers.
const shoutrrrDefaultTimeout = 30 * time.Second

const (
	// shoutrrrRedirectRefused starts the cause of a request that shoutrrr
	// stopped at a redirect. Its ErrRedirectRefused is in an internal package.
	shoutrrrRedirectRefused = "redirect not followed"
	// genericRedirectStatus follows generic.ErrUnexpectedStatus for a 3xx reply.
	genericRedirectStatus = ": 3"
	// shoutrrrURLNumber precedes the number of the rejected URL in an error.
	shoutrrrURLNumber = ": URL "
	// shoutrrrValidOptions starts the list of options in a format.ErrInvalidConfigKey error.
	shoutrrrValidOptions = " (valid keys: "
)

// fixedRejections are shoutrrr errors whose own text, and the text before it in a
// reason, quotes nothing of the URL except the names of known options. They cover the
// services that the settings page offers, and email.
var fixedRejections = []error{
	router.ErrParseURLFailed, router.ErrUnknownService, router.ErrEmptyFragment, router.ErrCustomURLsNotSupported,
	format.ErrConflictingKeys, format.ErrInvalidEnumValue, format.ErrInvalidBoolValue, format.ErrInvalidValueForType,
	format.ErrParseIntFailed, format.ErrParseUintFailed, format.ErrParseDurationFailed,
	discord.ErrInvalidWebhookID, discord.ErrMissingWebhookID, discord.ErrMissingToken, discord.ErrIllegalURLArgument,
	discord.ErrInvalidThreadID, discord.ErrInvalidThreadName, discord.ErrThreadIDAndName,
	gotify.ErrInvalidToken, gotify.ErrHostMissing,
	ifttt.ErrMissingEvents, ifttt.ErrMissingWebhookID,
	ifttt.ErrInvalidMessageValue, ifttt.ErrInvalidTitleValue, ifttt.ErrTitleMessageConflict,
	ntfy.ErrInvalidTopic, ntfy.ErrTopicRequired,
	pushover.ErrTokenMissing, pushover.ErrUserMissing, pushover.ErrInvalidPriority, pushover.ErrInvalidRetry,
	pushover.ErrInvalidExpire, pushover.ErrInvalidTimestamp, pushover.ErrInvalidEncryptionKey,
	slack.ErrInvalidToken, slack.ErrMismatchedTokenSeparators,
	smtp.ErrFromAddressMissing, smtp.ErrToAddressMissing, smtp.ErrInvalidAddress, smtp.ErrHostMissing,
	telegram.ErrInvalidToken, telegram.ErrInvalidThreadID, telegram.ErrInvalidAPIURL, telegram.ErrNoChannelsDefined,
}

// ShoutrrrProvider sends via nicholas-fedor/shoutrrr
// Creates a single sender for multiple URLs.
//
// When Telegram URLs are present in the URL list, the provider automatically
// enhances delivery by using Telegram's sendPhoto API (with the bird image from
// notification metadata) instead of the plain-text sendMessage that Shoutrrr
// normally uses. This produces full-size embedded photos in Telegram chats.
// Falls back to Shoutrrr's text-only send when no image URL is available, and to a
// Telegram text message for a chat that refuses the photo.
type ShoutrrrProvider struct {
	name              string
	enabled           bool
	urls              []string
	types             map[string]bool
	sender            *router.ServiceRouter
	nonTelegramSender *router.ServiceRouter // non-nil only in mixed Telegram+other configs
	timeout           time.Duration
	telegramChats     []parsedTelegramChat // parsed from Telegram URLs; nil for non-Telegram configs
	telegramClient    *httpclient.Client   // HTTP client for direct Telegram API calls
	// telegramAPIBase is the Telegram Bot API base URL.
	// Override in tests to point at a mock server.
	telegramAPIBase string
	// photoRetries remembers what a partly delivered notification already reached.
	photoRetries telegramRetryState
}

func NewShoutrrrProvider(name string, enabled bool, urls, supportedTypes []string, timeout time.Duration) *ShoutrrrProvider {
	sp := &ShoutrrrProvider{
		name:            strings.TrimSpace(name),
		enabled:         enabled,
		urls:            slices.Clone(urls),
		types:           map[string]bool{},
		timeout:         timeout,
		telegramAPIBase: telegramAPIBase,
	}
	if sp.name == "" {
		sp.name = "shoutrrr"
	}
	if len(supportedTypes) == 0 {
		sp.types["error"] = true
		sp.types["warning"] = true
		sp.types["info"] = true
		sp.types["detection"] = true
		sp.types["system"] = true
	} else {
		for _, t := range supportedTypes {
			sp.types[t] = true
		}
	}

	// Parse Telegram URLs for photo-send support.
	if chats := parseTelegramShoutrrrURLs(urls); len(chats) > 0 {
		sp.telegramChats = chats
		sp.telegramClient = newTelegramHTTPClient(timeout)
	}

	return sp
}

func (s *ShoutrrrProvider) GetName() string          { return s.name }
func (s *ShoutrrrProvider) IsEnabled() bool          { return s.enabled }
func (s *ShoutrrrProvider) SupportsType(t Type) bool { return s.types[string(t)] }

func (s *ShoutrrrProvider) ValidateConfig() error {
	if !s.enabled {
		return nil
	}
	if len(s.urls) == 0 {
		return errors.Newf("at least one URL is required").Component("notification").Category(errors.CategoryConfiguration).Build()
	}
	// Build sender to validate URLs
	sender, err := shoutrrr.CreateSenderWithOptions(stypes.SenderOptions{}, s.urls...)
	if err != nil {
		return rejectedURLError(err, s.urls)
	}
	s.sender = sender
	s.sender.Timeout = s.sendTimeout()
	s.sender.SetLogger(log.New(io.Discard, "", 0))

	// For mixed Telegram+other-service configs, build a separate Shoutrrr sender
	// restricted to the non-Telegram URLs. When the Telegram photo path is taken,
	// those destinations still receive a text delivery without duplicate Telegram
	// messages.
	if len(s.telegramChats) > 0 {
		var nonTGURLs []string
		for _, u := range s.urls {
			if !strings.HasPrefix(strings.ToLower(u), "telegram://") {
				nonTGURLs = append(nonTGURLs, u)
			}
		}
		if len(nonTGURLs) > 0 {
			ntSender, ntErr := shoutrrr.CreateSenderWithOptions(stypes.SenderOptions{}, nonTGURLs...)
			if ntErr != nil {
				return rejectedURLError(ntErr, nonTGURLs)
			}
			ntSender.Timeout = s.sender.Timeout
			ntSender.SetLogger(log.New(io.Discard, "", 0))
			s.nonTelegramSender = ntSender
		}
	}
	return nil
}

// sendTimeout returns the configured timeout, or a sane default to prevent
// indefinite hangs.
func (s *ShoutrrrProvider) sendTimeout() time.Duration {
	if s.timeout > 0 {
		return s.timeout
	}
	return shoutrrrDefaultTimeout
}

// rejectedURLError returns why shoutrrr rejected one of urls. It holds no text of the
// URL except its scheme and the names of known options, because shoutrrr can quote a
// part of a password: an unescaped "/", "?" or "#" in it makes the rest a path or options.
func rejectedURLError(err error, urls []string) error {
	// shoutrrr stops at the first URL it rejects and gives its number before the reason.
	_, numbered, _ := strings.Cut(err.Error(), shoutrrrURLNumber)
	number, reason, _ := strings.Cut(numbered, ": ")
	i, convErr := strconv.Atoi(number)
	if convErr != nil || i < 0 || i >= len(urls) {
		return errors.NewStd("a service URL was rejected")
	}
	return fmt.Errorf("service URL %d was rejected: %s (special characters in a password must be percent-encoded)",
		i+1, rejectionReason(err, reason))
}

// rejectionReason returns the part of shoutrrr's reason that quotes nothing of the URL.
func rejectionReason(err error, reason string) string {
	if errors.Is(err, format.ErrInvalidConfigKey) {
		// The name of an unknown option comes first and can be a part of a password.
		if i := strings.LastIndex(reason, shoutrrrValidOptions); i >= 0 {
			return "unknown option" + reason[i:]
		}
		return "unknown option"
	}
	for _, fixed := range fixedRejections {
		if errors.Is(err, fixed) {
			if before, _, found := strings.Cut(reason, fixed.Error()); found {
				return before + fixed.Error()
			}
		}
	}
	return "check its address and options"
}

func (s *ShoutrrrProvider) Send(ctx context.Context, n *Notification) error {
	// When Telegram URLs are configured and a public image URL is available,
	// deliver via Telegram's sendPhoto API (embedded photo) instead of the
	// text-only sendMessage. Non-Telegram destinations still receive text via
	// nonTelegramSender. The Telegram URL never goes through Shoutrrr here: that
	// would duplicate the photo message in every chat that did get it.
	if len(s.telegramChats) > 0 {
		if imgURL := extractPublicImageURL(n); imgURL != "" {
			return s.sendWithTelegramPhotos(ctx, n, imgURL)
		}
	}
	// No Telegram photo path (no Telegram URLs, or no public image URL): deliver
	// text via the full Shoutrrr router. When Telegram is configured without an
	// image, this correctly sends a Telegram text message (no photo to embed).
	return s.sendViaShoutrrr(n)
}

// sendWithTelegramPhotos sends a photo with caption to every configured Telegram
// chat, and text to the other services. When the dispatcher retries a notification
// that reached only some of them, those are not sent to again.
func (s *ShoutrrrProvider) sendWithTelegramPhotos(ctx context.Context, n *Notification, imgURL string) error {
	if s.telegramClient == nil {
		return errors.Newf("telegram client not initialized").Component("notification").Category(errors.CategoryIntegration).Build()
	}
	caption := buildTelegramCaption(n, imgURL)
	sends := make([]func() error, 0, len(s.telegramChats)+1)
	for i := range s.telegramChats {
		sends = append(sends, func() error {
			// The HTTP client's own timeout does not apply when ctx has a deadline,
			// and the dispatcher's may be longer than this provider's.
			chatCtx, cancel := context.WithTimeout(ctx, s.sendTimeout())
			defer cancel()
			return sendTelegramPhoto(chatCtx, s.telegramClient, s.telegramAPIBase, &s.telegramChats[i], imgURL, caption)
		})
	}
	if s.nonTelegramSender != nil {
		sends = append(sends, func() error { return s.sendWithSender(s.nonTelegramSender, n) })
	}
	return s.photoRetries.run(n.ID, sends)
}

// sendViaShoutrrr delivers the notification as a plain text message through the
// Shoutrrr router. Used when no image URL is available or for non-Telegram URLs.
func (s *ShoutrrrProvider) sendViaShoutrrr(n *Notification) error {
	return s.sendWithSender(s.sender, n)
}

// sendWithSender delivers a notification as plain text via the given Shoutrrr router.
func (s *ShoutrrrProvider) sendWithSender(sender *router.ServiceRouter, n *Notification) error {
	if sender == nil {
		return errors.Newf("shoutrrr sender not initialized").Component("notification").Category(errors.CategoryIntegration).Build()
	}

	body := n.Message
	params := stypes.Params{}
	if n.Title != "" {
		params.SetTitle(n.Title)
	}
	// WrapError sanitizes any URLs that may contain tokens/credentials
	var firstErr error
	for _, e := range sender.Send(body, &params) {
		if isUnfollowedRedirect(e) {
			// Takes precedence over other errors: a retry would resend to this URL too.
			return privacy.WrapError(e)
		}
		if firstErr == nil {
			firstErr = e
		}
	}
	return privacy.WrapError(firstErr) // nil stays nil
}

// isUnfollowedRedirect reports whether err holds a redirect that shoutrrr
// refused to follow, or a 3xx reply without a Location header from a generic
// webhook or a service that reports a jsonclient.Error, such as ntfy and Gotify.
// It does not recognize a redirect loop, or a 3xx reply of other services. The
// server may have acted on the message before it redirected (a Google Apps Script
// web app does), so a retry can deliver the message twice.
func isUnfollowedRedirect(err error) bool {
	// A service that sends to several targets joins their errors.
	if joined, ok := errors.AsType[interface {
		error
		Unwrap() []error
	}](err); ok && slices.ContainsFunc(joined.Unwrap(), isUnfollowedRedirect) {
		return true
	}
	// A redirect refused by shoutrrr's redirect policy, on any service.
	if urlErr, ok := errors.AsType[*url.Error](err); ok && urlErr.Err != nil {
		return strings.HasPrefix(urlErr.Err.Error(), shoutrrrRedirectRefused)
	}
	// A 3xx reply without a Location header, on services that use the JSON client.
	if reply, ok := errors.AsType[jsonclient.Error](err); ok {
		return reply.StatusCode >= http.StatusMultipleChoices && reply.StatusCode < http.StatusBadRequest
	}
	// The same reply to a generic webhook, whose error has no status field.
	return errors.Is(err, generic.ErrUnexpectedStatus) &&
		strings.Contains(err.Error(), generic.ErrUnexpectedStatus.Error()+genericRedirectStatus)
}
