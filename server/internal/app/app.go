package app

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/conversation"
	"github.com/TimeRunis/tr-chat/server/internal/event"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/httpapi"
	"github.com/TimeRunis/tr-chat/server/internal/invitation"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/realtime"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
	"github.com/TimeRunis/tr-chat/server/internal/user"
)

// App owns the HTTP entry point and the background jobs that share its database.
// The caller owns the database and closes it after Close returns.
type App struct {
	http.Handler
	hub     *realtime.Hub
	stop    context.CancelFunc
	workers sync.WaitGroup
}

func New(db *store.DB, mode auth.RegistrationMode, files *storage.Stores) *App {
	if !mode.Valid() {
		mode = auth.RegistrationClosed
	}
	users := user.New(db)
	messages := message.New(db)
	conversations := conversation.New(db, messages)
	hub := realtime.New(users)
	attachments := media.New(db, files, users, conversations)
	api := httpapi.API{
		Accounts: auth.New(db), Users: users, Registration: mode, Groups: group.New(db, conversations),
		Conversations: conversations, Invitations: invitation.New(db), Messages: messages,
		Media: attachments, Files: files, Hub: hub, Ping: db.Ping,
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{Handler: api.Router(), hub: hub, stop: cancel}
	dispatcher := event.New(db, messages)
	a.workers.Go(func() { dispatcher.Dispatch(ctx, hub.Notify) })
	if files != nil {
		a.workers.Go(func() { files.CheckStartup(ctx, slog.Default()) })
		a.workers.Go(func() { attachments.CleanFiles(ctx) })
		a.workers.Go(func() { attachments.CleanStickers(ctx) })
		a.workers.Go(func() { attachments.RunRetention(ctx) })
	}
	return a
}

func (a *App) Close() {
	a.stop()
	a.hub.Shutdown()
	a.workers.Wait()
}
