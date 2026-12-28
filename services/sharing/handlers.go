package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/acilerts/cloud-drive/internal/events"
	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

type Server struct {
	store         *Store
	users         *UsersClient
	logger        *slog.Logger
	jwtPub        ed25519.PublicKey
	internalToken string
	bus           atomic.Pointer[events.Bus]
}

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /groups", s.handleCreateGroup)
	mux.HandleFunc("GET /groups", s.handleListGroups)
	mux.HandleFunc("DELETE /groups/{id}", s.handleDeleteGroup)
	mux.HandleFunc("POST /groups/{id}/members", s.handleAddMember)
	mux.HandleFunc("DELETE /groups/{id}/members/{userId}", s.handleRemoveMember)

	mux.HandleFunc("POST /shares", s.handleCreateShare)
	mux.HandleFunc("GET /shares/by-me", s.handleSharedByMe)
	mux.HandleFunc("GET /shares/with-me", s.handleSharedWithMe)
	mux.HandleFunc("DELETE /shares/{shareId}", s.handleRevokeShare)
	mux.HandleFunc("GET /resources/{id}/shares", s.handleResourceShares)

	mux.HandleFunc("GET /internal/access",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalAccess))
	mux.HandleFunc("GET /internal/resources/{id}/audience",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalAudience))

	mux.HandleFunc("GET /internal/search",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalSearch))

	mux.HandleFunc("GET /internal/shared-roots",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalSharedRoots))

	mux.HandleFunc("GET /internal/resources/{id}/shares",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalResourceShares))
}

func (s *Server) internalError(w http.ResponseWriter, msg string, err error) {
	s.logger.Error(msg, "error", err)
	platform.WriteError(w, http.StatusInternalServerError, "internal error")
}

func (s *Server) fieldError(w http.ResponseWriter, endpoint, field, msg string) {
	s.logger.Warn("validation failed", "endpoint", endpoint, "fields", []string{field})
	platform.WriteJSON(w, http.StatusBadRequest, map[string]any{
		"error": "validation failed", "fields": map[string]string{field: msg}})
}

func (s *Server) badBody(w http.ResponseWriter, endpoint string) {
	s.logger.Warn("validation failed", "endpoint", endpoint, "reason", "invalid_json")
	platform.WriteError(w, http.StatusBadRequest, "invalid request body")
}

func (s *Server) auth(w http.ResponseWriter, r *http.Request) (string, bool) {
	claims, ok := platform.Authenticate(w, r, s.jwtPub, s.logger)
	if !ok {
		return "", false
	}
	if !objectIDPattern.MatchString(claims.Subject) {
		s.logger.Warn("access denied", "reason", "bad_subject")
		platform.WriteError(w, http.StatusUnauthorized, "invalid or expired token")
		return "", false
	}
	return claims.Subject, true
}

func (s *Server) ctx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 10*time.Second)
}

func (s *Server) emit(ctx context.Context, subject string, ev events.Event) {
	bus := s.bus.Load()
	if bus == nil || !bus.Connected() {
		s.logger.Warn("event not published, bus unavailable", "subject", subject)
		return
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := bus.Publish(pctx, subject, ev); err != nil {
		s.logger.Error("event publish failed", "subject", subject, "error", err)
	}
}

func (s *Server) lookupUser(w http.ResponseWriter, r *http.Request, email string) (*UserInfo, bool) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	info, err := s.users.LookupByEmail(ctx, email)
	switch {
	case err == nil:
		return info, true
	case errors.Is(err, ErrUserNotFound):
		platform.WriteError(w, http.StatusNotFound, "user not found")
	case errors.Is(err, resilience.ErrUnavailable):
		w.Header().Set("Retry-After", "10")
		platform.WriteError(w, http.StatusServiceUnavailable, "user directory is temporarily unavailable")
	default:
		s.internalError(w, "user lookup failed", err)
	}
	return nil, false
}

type emailBody struct {
	Email string `json:"email"`
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := platform.DecodeJSON(w, r, &req); err != nil {
		s.badBody(w, "group_create")
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validGroupName(name) {
		s.fieldError(w, "group_create", "name", "Naziv: 1 do 50 karaktera (slova, cifre, razmak, - _ .)")
		return
	}
	id := events.NewID()
	ctx, cancel := s.ctx(r)
	defer cancel()
	created, err := s.store.CreateGroup(ctx, uid, id, name, maxGroupsPerUser)
	if err != nil {
		s.internalError(w, "create group failed", err)
		return
	}
	if !created {
		platform.WriteJSON(w, http.StatusConflict,
			map[string]string{"error": "group limit reached", "code": "group_limit"})
		return
	}
	s.logger.Info("group created", "userId", uid, "groupId", id)
	s.emit(r.Context(), events.SubjGroupCreated, &events.GroupCreated{GroupID: id, OwnerID: uid, Name: name})
	platform.WriteJSON(w, http.StatusCreated, map[string]string{"id": id, "name": name})
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	groups, err := s.store.ListGroups(ctx, uid)
	if err != nil {
		s.internalError(w, "list groups failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"groups": groups})
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !groupIDPattern.MatchString(id) {
		s.fieldError(w, "group_delete", "id", "Neispravan ID grupe")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteGroup(ctx, uid, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			platform.WriteError(w, http.StatusNotFound, "group not found")
			return
		}
		s.internalError(w, "delete group failed", err)
		return
	}
	s.logger.Info("group deleted", "userId", uid, "groupId", id)
	s.emit(r.Context(), events.SubjGroupDeleted, &events.GroupDeleted{GroupID: id, OwnerID: uid})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	gid := r.PathValue("id")
	if !groupIDPattern.MatchString(gid) {
		s.fieldError(w, "member_add", "id", "Neispravan ID grupe")
		return
	}
	var req emailBody
	if err := platform.DecodeJSON(w, r, &req); err != nil {
		s.badBody(w, "member_add")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if !validEmail(email) {
		s.fieldError(w, "member_add", "email", "Neispravna imejl adresa")
		return
	}
	info, ok := s.lookupUser(w, r, email)
	if !ok {
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	added, err := s.store.AddMember(ctx, uid, gid, *info)
	if errors.Is(err, ErrNotFound) {
		platform.WriteError(w, http.StatusNotFound, "group not found")
		return
	}
	if err != nil {
		s.internalError(w, "add member failed", err)
		return
	}
	if added {
		s.logger.Info("group member added", "userId", uid, "groupId", gid, "memberId", info.ID)
		s.emit(r.Context(), events.SubjMemberAdded, &events.MemberChanged{GroupID: gid, OwnerID: uid, MemberID: info.ID})
	}
	platform.WriteJSON(w, http.StatusOK, Member{ID: info.ID, Email: info.Email, Name: info.DisplayName()})
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	gid, member := r.PathValue("id"), r.PathValue("userId")
	if !groupIDPattern.MatchString(gid) || !objectIDPattern.MatchString(member) {
		s.fieldError(w, "member_remove", "id", "Neispravan ID")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.RemoveMember(ctx, uid, gid, member); err != nil {
		if errors.Is(err, ErrNotFound) {
			platform.WriteError(w, http.StatusNotFound, "member not found")
			return
		}
		s.internalError(w, "remove member failed", err)
		return
	}
	s.logger.Info("group member removed", "userId", uid, "groupId", gid, "memberId", member)
	s.emit(r.Context(), events.SubjMemberRemoved, &events.MemberChanged{GroupID: gid, OwnerID: uid, MemberID: member})
	w.WriteHeader(http.StatusNoContent)
}

type createShareReq struct {
	ResourceID  string `json:"resourceId"`
	GranteeType string `json:"granteeType"`
	Email       string `json:"email"`
	GroupID     string `json:"groupId"`
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	var req createShareReq
	if err := platform.DecodeJSON(w, r, &req); err != nil {
		s.badBody(w, "share_create")
		return
	}
	if !objectIDPattern.MatchString(req.ResourceID) {
		s.fieldError(w, "share_create", "resourceId", "Neispravan ID resursa")
		return
	}

	shareID := events.NewID()
	var (
		res        *ShareResult
		err        error
		granteeID  string
		recipients []string
	)
	ctx, cancel := s.ctx(r)
	defer cancel()

	s.rememberOwner(ctx, uid)

	switch req.GranteeType {
	case "user":
		email := strings.ToLower(strings.TrimSpace(req.Email))
		if !validEmail(email) {
			s.fieldError(w, "share_create", "email", "Neispravna imejl adresa")
			return
		}
		info, ok := s.lookupUser(w, r, email)
		if !ok {
			return
		}
		if info.ID == uid {
			s.fieldError(w, "share_create", "email", "Ne možete deliti sami sa sobom")
			return
		}
		res, err = s.store.CreateUserShare(ctx, uid, req.ResourceID, *info, shareID)
		granteeID, recipients = info.ID, []string{info.ID}
	case "group":
		if !groupIDPattern.MatchString(req.GroupID) {
			s.fieldError(w, "share_create", "groupId", "Neispravan ID grupe")
			return
		}
		res, err = s.store.CreateGroupShare(ctx, uid, req.ResourceID, req.GroupID, shareID)
		granteeID = req.GroupID
		if res != nil {
			for _, id := range res.MemberIDs {
				if id != uid {
					recipients = append(recipients, id)
				}
			}
		}
	default:
		s.fieldError(w, "share_create", "granteeType", "Dozvoljeno: user ili group")
		return
	}

	if errors.Is(err, ErrNotFound) {
		platform.WriteError(w, http.StatusNotFound, "resource or group not found")
		return
	}
	if err != nil {
		s.internalError(w, "create share failed", err)
		return
	}

	if res.Created {
		s.logger.Info("share created", "userId", uid, "resourceId", req.ResourceID,
			"granteeType", req.GranteeType, "granteeId", granteeID)
		s.emit(r.Context(), events.SubjShareCreated, &events.ShareCreated{
			ShareID: res.ShareID, ResourceID: req.ResourceID, ResourceName: res.ResourceName,
			ResourceKind: res.ResourceKind, OwnerID: uid, GranteeType: req.GranteeType,
			GranteeID: granteeID, RecipientIDs: recipients,
		})
	}
	status := http.StatusCreated
	if !res.Created {
		status = http.StatusOK
	}
	platform.WriteJSON(w, status, map[string]any{
		"shareId": res.ShareID, "resourceId": req.ResourceID, "resourceName": res.ResourceName,
		"granteeType": req.GranteeType, "granteeId": granteeID,
	})
}

func (s *Server) handleSharedByMe(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	rows, err := s.store.SharesByOwner(ctx, uid, "")
	if err != nil {
		s.internalError(w, "list shares failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"shares": rows})
}

func (s *Server) handleResourceShares(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !objectIDPattern.MatchString(id) {
		s.fieldError(w, "resource_shares", "id", "Neispravan ID resursa")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	rows, err := s.store.SharesByOwner(ctx, uid, id)
	if err != nil {
		s.internalError(w, "list resource shares failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"shares": rows})
}

func (s *Server) handleSharedWithMe(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	items, err := s.store.SharedWithUser(ctx, uid)
	if err != nil {
		s.internalError(w, "list shared items failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.auth(w, r)
	if !ok {
		return
	}
	id := r.PathValue("shareId")
	if !groupIDPattern.MatchString(id) {
		s.fieldError(w, "share_revoke", "shareId", "Neispravan ID deljenja")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	rv, err := s.store.RevokeShare(ctx, uid, id)
	if errors.Is(err, ErrNotFound) {
		platform.WriteError(w, http.StatusNotFound, "share not found")
		return
	}
	if err != nil {
		s.internalError(w, "revoke share failed", err)
		return
	}
	s.logger.Info("share revoked", "userId", uid, "shareId", id, "resourceId", rv.ResourceID)
	s.emit(r.Context(), events.SubjShareRevoked, &events.ShareRevoked{
		ShareID: id, ResourceID: rv.ResourceID, OwnerID: uid,
		GranteeType: rv.GranteeType, GranteeID: rv.GranteeID,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleInternalAccess(w http.ResponseWriter, r *http.Request) {
	uid, rid := r.URL.Query().Get("userId"), r.URL.Query().Get("resourceId")
	if !objectIDPattern.MatchString(uid) || !objectIDPattern.MatchString(rid) {
		platform.WriteError(w, http.StatusBadRequest, "invalid parameters")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	allowed, found, owner, err := s.store.HasAccess(ctx, uid, rid)
	if err != nil {
		s.internalError(w, "access check failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"allowed": allowed, "found": found, "ownerId": owner})
}

func (s *Server) handleInternalAudience(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !objectIDPattern.MatchString(id) {
		platform.WriteError(w, http.StatusBadRequest, "invalid id")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	owner, ids, err := s.store.Audience(ctx, id)
	if errors.Is(err, ErrNotFound) {
		platform.WriteError(w, http.StatusNotFound, "resource not found")
		return
	}
	if err != nil {
		s.internalError(w, "audience lookup failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"ownerId": owner, "userIds": ids})
}
