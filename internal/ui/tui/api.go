package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	tea "charm.land/bubbletea/v2"
	goahttp "goa.design/goa/v3/http"
	goa "goa.design/goa/v3/pkg"

	genassistant "github.com/ikawaha/ebira/gen/assistant"
	genauth "github.com/ikawaha/ebira/gen/auth"
	assistantcli "github.com/ikawaha/ebira/gen/http/assistant/client"
	authcli "github.com/ikawaha/ebira/gen/http/auth/client"
	notescli "github.com/ikawaha/ebira/gen/http/notes/client"
	gennotes "github.com/ikawaha/ebira/gen/notes"
	"github.com/ikawaha/ebira/internal/authclient"
)

// Clients holds the API clients of the services the UI uses.
type Clients struct {
	Notes     *gennotes.Client
	Assistant *genassistant.Client
	Auth      *genauth.Client
	// Web is the URL of the web UI, where people sign in with a passkey:
	// on localhost, which passkeys belong to.
	Web string
	// session is sent with every request once the TUI is signed in, through
	// a device flow approved in the web UI (see internal/authclient).
	session *authclient.Cookie
}

// SetSession makes the clients send session with every request.
func (c *Clients) SetSession(session string) {
	if c.session != nil {
		c.session.Set(session)
	}
}

// NewClient returns the API clients for the server at rawURL, such as
// http://localhost:13579.
func NewClient(rawURL string) (*Clients, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid server URL %q", rawURL)
	}
	session := authclient.NewCookie()
	hc := &http.Client{Transport: session}
	c := notescli.NewClient(u.Scheme, u.Host, hc, goahttp.RequestEncoder, goahttp.ResponseDecoder, false)
	a := assistantcli.NewClient(u.Scheme, u.Host, hc, goahttp.RequestEncoder, goahttp.ResponseDecoder, false)
	au := authcli.NewClient(u.Scheme, u.Host, hc, goahttp.RequestEncoder, goahttp.ResponseDecoder, false)
	web := u.Scheme + "://localhost/"
	if p := u.Port(); p != "" {
		web = u.Scheme + "://localhost:" + p + "/"
	}
	return &Clients{
		Notes: gennotes.NewClient(c.List(), c.Get(), c.Create(), c.Update(), c.Delete(), c.MoveNotes(), c.TrashNotes(), c.Search(), c.Restore(), c.Move(), c.CreateSeparator(), c.UpdateSeparator(), c.DeleteSeparator(), c.MoveSeparator(), c.Notebooks(), c.Tags(), c.Marks(), c.SetMarks(), c.SetPinned(), c.ArchiveNotes(), c.ArchiveCandidates(), c.SaveMarkNames(), c.CreateNotebook(), c.SaveNotebook(), c.MoveNotebook(), c.DeleteNotebook(), c.TrashedNotebooks(), c.RestoreNotebook(), c.DeleteTrashedNotebook(), c.EmptyTrash(), c.Import(),
			nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, // the methods for AI clients, which the TUI does not use
			c.AddFile(), c.GetFile(), c.DeleteFile(), c.History(), c.HistoryVersion(), c.FileHistory(), c.RestoreFile(), c.CheckFiles(), c.Events(), c.GitStatus(), c.GitSync(), c.ZennStatus(), c.ExportZenn(), c.AddGuide(), c.PreviewStyle(), c.SetPreviewStyle(), c.Settings(), c.SaveSettings(), c.RestartServer(), c.Sync()),
		Assistant: genassistant.NewClient(a.Status(), a.Ask()),
		Auth:      genauth.NewClient(au.Status(), au.RegisterBegin(), au.RegisterFinish(), au.LoginBegin(), au.LoginFinish(), au.DeviceStart(), au.DeviceToken(), au.DeviceRequest(), au.DeviceApprove(), au.Passkeys(), au.DeletePasskey(), au.RevokeSessions(), au.Logout()),
		Web:       web,
		session:   session,
	}, nil
}

// eventMsg carries a note event from the server.
type eventMsg struct{ ev *gennotes.NoteEvent }

// connMsg reports the state of the event stream.
type connMsg struct {
	live bool
	err  error
}

// WatchEvents subscribes to the server's event stream and forwards events to
// send until ctx is done, reconnecting with backoff when the stream breaks.
func WatchEvents(ctx context.Context, api *gennotes.Client, send func(tea.Msg)) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := readEvents(ctx, api, staleAfter, func(ev *gennotes.NoteEvent) {
			switch ev.Type {
			case "ping":
				return // the stream is alive; nothing changed
			case "ready":
				backoff = time.Second
				send(connMsg{live: true})
			}
			send(eventMsg{ev: ev})
		})
		if ctx.Err() != nil {
			return
		}
		send(connMsg{live: false, err: err})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 10*time.Second)
	}
}

// staleAfter is how long the event stream may stay quiet before it is taken
// for dead and opened again. The server sends a ping every 30 seconds on a
// quiet stream, so this leaves room for two to be late.
const staleAfter = 75 * time.Second

// errStale tells that the event stream was quiet for longer than staleAfter.
var errStale = errors.New("no event from the server for a while")

func readEvents(ctx context.Context, api *gennotes.Client, stale time.Duration, fn func(*gennotes.NoteEvent)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// A stream that dies without closing would wait forever; a timer that
	// each event resets cancels it instead. A server too old to send pings
	// gets its stream opened again now and then, which costs a reload.
	timer := time.AfterFunc(stale, func() { cancel(errStale) })
	defer timer.Stop()
	stream, err := api.Events(ctx, &gennotes.EventsPayload{})
	if err != nil {
		return err
	}
	if c, ok := stream.(io.Closer); ok {
		defer c.Close()
	}
	for {
		ev, err := stream.RecvWithContext(ctx)
		if err != nil {
			if cause := context.Cause(ctx); errors.Is(cause, errStale) {
				return cause
			}
			return err
		}
		timer.Reset(stale)
		fn(ev)
	}
}

// errorName returns the name of a Goa service error, such as
// "precondition_failed", or "" for other errors.
func errorName(err error) string {
	var se *goa.ServiceError
	if errors.As(err, &se) {
		return se.Name
	}
	return ""
}

// errorMessage returns the message of a service error, or err as text.
func errorMessage(err error) string {
	var se *goa.ServiceError
	if errors.As(err, &se) {
		return se.Message
	}
	return err.Error()
}
