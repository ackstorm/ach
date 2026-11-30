// SPDX-License-Identifier: Apache-2.0

// Package subscriptions serves /platform/subscriptions/chatgpt: a person
// stores, reads and drops their ChatGPT subscription login, which the
// forwarder sets on their requests to chatgpt models. pk_ callers only.
package subscriptions

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ackstorm/ach/internal/audit"
	"github.com/ackstorm/ach/internal/chatgpt"
	"github.com/ackstorm/ach/internal/chatgptlogin"
	"github.com/ackstorm/ach/internal/db"
	"github.com/ackstorm/ach/internal/keys"
	pamw "github.com/ackstorm/ach/internal/platformapi/middleware"
	"github.com/ackstorm/ach/internal/platformapi/render"
)

// Store is the slice of internal/db the handlers use.
type Store interface {
	Get(ctx context.Context, owner string) (*db.ChatGPTLogin, error)
	Put(ctx context.Context, l db.ChatGPTLogin) error
	Delete(ctx context.Context, owner string) (bool, error)
}

// Deps wires the handlers.
type Deps struct {
	Store  Store
	DEK    []byte
	Audit  *slog.Logger
	Logger *slog.Logger
}

// Status is the GET/PUT answer. It never carries a token.
type Status struct {
	Provider        string     `json:"provider"`
	Connected       bool       `json:"connected"`
	Plan            string     `json:"plan,omitempty"`
	ChatGPTEmail    string     `json:"chatgpt_email,omitempty"`
	AccessExpiresAt *time.Time `json:"access_expires_at,omitempty"`
	LastRefreshAt   *time.Time `json:"last_refresh_at,omitempty"`
}

func statusOf(l *db.ChatGPTLogin) Status {
	if l == nil {
		return Status{Provider: "chatgpt"}
	}
	return Status{Provider: "chatgpt", Connected: true, Plan: l.Plan, ChatGPTEmail: l.ChatGPTEmail,
		AccessExpiresAt: &l.AccessExpiresAt, LastRefreshAt: &l.LastRefreshAt}
}

// Mount registers the routes on an authenticated router.
func Mount(r chi.Router, d Deps) {
	r.Get("/platform/subscriptions/chatgpt", d.get)
	r.Put("/platform/subscriptions/chatgpt", d.put)
	r.Delete("/platform/subscriptions/chatgpt", d.delete)
}

// owner returns the caller's email, or answers 401 invalid_key_type for
// anything but a personal identity: an ek_ acts with its owner's login
// but never manages it.
func owner(w http.ResponseWriter, r *http.Request) (string, bool) {
	kc, _ := pamw.KeyContextFromCtx(r.Context())
	if kc.KeyType != keys.PrefixPk || kc.OwnerEmail == "" {
		render.Error(w, http.StatusUnauthorized, audit.OutcomeInvalidKeyType,
			"a subscription login needs your personal identity (ach-cli login)", pamw.RequestIDFromCtx(r.Context()))
		return "", false
	}
	return kc.OwnerEmail, true
}

func (d Deps) get(w http.ResponseWriter, r *http.Request) {
	email, ok := owner(w, r)
	if !ok {
		return
	}
	l, err := d.Store.Get(r.Context(), email)
	if err != nil {
		d.internal(w, r, err)
		return
	}
	render.JSON(w, http.StatusOK, statusOf(l))
}

func (d Deps) put(w http.ResponseWriter, r *http.Request) {
	email, ok := owner(w, r)
	if !ok {
		return
	}
	reqID := pamw.RequestIDFromCtx(r.Context())
	var body chatgpt.Tokens
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.AccessToken == "" || body.RefreshToken == "" {
		render.Error(w, http.StatusBadRequest, "invalid_argument", "access_token and refresh_token are required", reqID)
		return
	}
	now := time.Now()
	l, err := chatgptlogin.Seal(d.DEK, email, body, now)
	if err != nil || !l.AccessExpiresAt.After(now) {
		render.Error(w, http.StatusBadRequest, "invalid_argument", "access_token is not a valid ChatGPT access token", reqID)
		return
	}
	if err := d.Store.Put(r.Context(), l); err != nil {
		d.internal(w, r, err)
		return
	}
	d.emit(r, audit.ActionSubscriptionLogin, audit.OutcomeCreated)
	render.JSON(w, http.StatusOK, statusOf(&l))
}

func (d Deps) delete(w http.ResponseWriter, r *http.Request) {
	email, ok := owner(w, r)
	if !ok {
		return
	}
	removed, err := d.Store.Delete(r.Context(), email)
	if err != nil {
		d.internal(w, r, err)
		return
	}
	if removed {
		d.emit(r, audit.ActionSubscriptionLogout, audit.OutcomeRevoked)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d Deps) emit(r *http.Request, action, outcome string) {
	audit.EmitAudit(r.Context(), d.Audit, audit.Event{
		Action: action, Outcome: outcome, Actor: pamw.ActorFromCtx(r.Context()),
		RequestID: pamw.RequestIDFromCtx(r.Context()), Target: &audit.Target{Kind: "subscription", Name: "chatgpt"},
	})
}

func (d Deps) internal(w http.ResponseWriter, r *http.Request, err error) {
	d.Logger.Error("subscriptions: store failed", "err", err)
	render.Error(w, http.StatusInternalServerError, audit.OutcomeInternalError, "internal error", pamw.RequestIDFromCtx(r.Context()))
}

// DBStore is Store over Postgres.
type DBStore struct{ Pool *pgxpool.Pool }

func (s DBStore) Get(ctx context.Context, owner string) (*db.ChatGPTLogin, error) {
	return db.GetChatGPTLogin(ctx, s.Pool, owner)
}

func (s DBStore) Put(ctx context.Context, l db.ChatGPTLogin) error {
	return db.PutChatGPTLogin(ctx, s.Pool, l)
}

func (s DBStore) Delete(ctx context.Context, owner string) (bool, error) {
	return db.DeleteChatGPTLogin(ctx, s.Pool, owner)
}
