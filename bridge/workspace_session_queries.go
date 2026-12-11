package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

const workspaceSessionQueryEndpoint = "/v1/session-query"

type workspaceSessionQuery struct {
	ID          string             `json:"id,omitempty"`
	Interactive bool               `json:"interactive,omitempty"`
	Filter      *sessionListFilter `json:"filter,omitempty"`
	HerdrSocket string             `json:"herdr_socket,omitempty"`
}

type workspaceSessionReply struct {
	View  *sessionView  `json:"view,omitempty"`
	Views []sessionView `json:"views,omitempty"`
	Error string        `json:"error,omitempty"`
}

type workspaceSessionRuntimeKey struct{}

type workspaceSessionRuntime struct {
	path     string
	observer *workspaceSessionObserver
}

type workspaceSessionObserver struct {
	lifetime context.Context
	pending  singleflight.Group
}

// Observations are shared only while in flight, and only within the lifetime of
// the service and socket instance that owns the runtime.
func (o *workspaceSessionObserver) snapshot(ctx context.Context, socket string) (string, []herdrAgent, error) {
	identity := socketIdentity(socket)
	if identity == "" {
		return "", nil, errors.New(agentDiscoveryWarning)
	}
	wait := o.pending.DoChan(socket+"\x00"+identity, func() (any, error) {
		observed, agents, err := herdrAgentSnapshotOnSocket(o.lifetime, socket)
		if err != nil {
			return nil, err
		}
		if observed != identity {
			return nil, errors.New(agentDiscoveryWarning)
		}
		return agents, nil
	})
	select {
	case <-ctx.Done():
		return "", nil, ctx.Err()
	case result := <-wait:
		if result.Err != nil {
			return "", nil, result.Err
		}
		if socketIdentity(socket) != identity {
			return "", nil, errors.New(agentDiscoveryWarning)
		}
		return identity, result.Val.([]herdrAgent), nil
	}
}

// The request carries the caller's socket selection, independent of the
// environment of the process that first started the service.
func sessionDiscoverySocket(ctx context.Context) (string, *workspaceSessionObserver, error) {
	runtime, ok := ctx.Value(workspaceSessionRuntimeKey{}).(workspaceSessionRuntime)
	if !ok {
		socket, err := agentDiscoverySocket()
		return socket, nil, err
	}
	root, err := bridgeHome()
	if err != nil {
		return "", nil, err
	}
	if runtime.path == "" {
		socket, err := managedDiscoverySocket(root)
		return socket, runtime.observer, err
	}
	if !filepath.IsAbs(runtime.path) || !managedSocket(root, runtime.path) {
		return "", nil, errors.New(agentDiscoveryWarning)
	}
	return runtime.path, runtime.observer, nil
}

func registerWorkspaceSessionQueries(mux *http.ServeMux, lifetime context.Context, signalEffects func()) {
	observer := &workspaceSessionObserver{lifetime: lifetime}
	mux.HandleFunc("POST "+workspaceSessionQueryEndpoint, func(w http.ResponseWriter, r *http.Request) {
		var query workspaceSessionQuery
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, workspaceRequestLimit))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&query); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
			http.Error(w, "invalid workspace session query", http.StatusBadRequest)
			return
		}
		reply := readWorkspaceSessions(r.Context(), query, observer)
		if reply.View != nil && reply.View.CodexProfileSync != nil {
			signalEffects()
		}
		for _, view := range reply.Views {
			if view.CodexProfileSync != nil {
				signalEffects()
				break
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	})
}

func readWorkspaceSessions(ctx context.Context, query workspaceSessionQuery, observer *workspaceSessionObserver) workspaceSessionReply {
	ctx = context.WithValue(ctx, workspaceSessionRuntimeKey{}, workspaceSessionRuntime{path: query.HerdrSocket, observer: observer})
	service := harborService{}
	var reply workspaceSessionReply
	var err error
	switch {
	case query.Filter != nil && (query.ID != "" || query.Interactive):
		err = errors.New("choose a session detail, an interactive list, or list filters")
	case query.ID != "":
		if !validID(strings.TrimPrefix(query.ID, "external:")) {
			err = errors.New("invalid session ID")
			break
		}
		var view sessionView
		view, err = service.get(ctx, query.ID, query.Interactive)
		if err == nil {
			reply.View = &view
		}
	case query.Filter != nil:
		reply.Views, err = service.listFiltered(ctx, *query.Filter)
	default:
		reply.Views, err = service.list(ctx, query.Interactive)
	}
	if err != nil {
		reply.Error = err.Error()
	}
	return reply
}

func queryWorkspaceSessions(ctx context.Context, query workspaceSessionQuery) (workspaceSessionReply, error) {
	var reply workspaceSessionReply
	root, err := bridgeHome()
	if err != nil {
		return reply, err
	}
	if _, err := os.Lstat(filepath.Join(root, ".agent-harbor-bridge")); os.IsNotExist(err) {
		if err := ensureHome(root); err != nil {
			return reply, err
		}
	} else if err != nil {
		return reply, err
	}
	query.HerdrSocket = os.Getenv("HERDR_SOCKET_PATH")
	start, cancelStart := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStart()
	socket, err := connectWorkspaceService(start, root)
	if err != nil {
		return reply, err
	}
	request, cancelRequest := context.WithTimeout(ctx, 15*time.Second)
	defer cancelRequest()
	if err := callWorkspaceEndpoint(request, socket, workspaceSessionQueryEndpoint, "", query, &reply); err != nil {
		return reply, err
	}
	if reply.Error != "" {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func (workspaceAppService) ListContext(ctx context.Context) ([]sessionView, error) {
	reply, err := queryWorkspaceSessions(ctx, workspaceSessionQuery{Interactive: true})
	return reply.Views, err
}

func (workspaceAppService) listFiltered(ctx context.Context, filter sessionListFilter) ([]sessionView, error) {
	if filter.Directory != "" {
		filter.Directory = normalizeFilterDirectory(filter.Directory)
	}
	reply, err := queryWorkspaceSessions(ctx, workspaceSessionQuery{Filter: &filter})
	return reply.Views, err
}

func (workspaceAppService) GetContext(ctx context.Context, id string) (sessionView, error) {
	return queryWorkspaceSession(ctx, id, true)
}

func (workspaceAppService) sessionForShow(id string) (sessionView, error) {
	return queryWorkspaceSession(context.Background(), id, false)
}

func queryWorkspaceSession(ctx context.Context, id string, interactive bool) (sessionView, error) {
	if !validID(strings.TrimPrefix(id, "external:")) {
		return sessionView{}, errors.New("invalid session ID")
	}
	reply, err := queryWorkspaceSessions(ctx, workspaceSessionQuery{ID: id, Interactive: interactive})
	if err != nil {
		return sessionView{}, err
	}
	if reply.View == nil || reply.View.ID != id {
		return sessionView{}, errors.New("workspace service returned a different session")
	}
	return *reply.View, nil
}
