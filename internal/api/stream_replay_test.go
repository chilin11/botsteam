package api_test

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"botsteam/internal/core"
)

func TestEventReplayCheckpointFollowsAllPagesAndHonorsCursor(t *testing.T) {
	srv, db, request := setupTestServer(t)
	defer db.Close()
	ctx := context.Background()
	task := &core.Task{ID: "replay-task", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "Replay", Mode: core.ModeDirect}
	if err := db.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i := 0; i < 205; i++ {
		ev, err := db.RecordEvent(ctx, task.ID, "run", "text_delta", fmt.Sprintf("part-%d", i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ev.ID)
	}
	for _, skip := range []int{0, 203} {
		t.Run(fmt.Sprint(skip), func(t *testing.T) {
			streamCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			req := request("GET", "/api/events?project_id=proj_botsteam", nil).WithContext(streamCtx)
			if skip > 0 {
				req.Header.Set("Last-Event-ID", fmt.Sprint(ids[skip-1]))
			}
			httpServer := httptest.NewServer(srv)
			defer httpServer.Close()
			req.URL.Scheme = "http"
			req.URL.Host = strings.TrimPrefix(httpServer.URL, "http://")
			req.RequestURI = ""
			response, err := httpServer.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			scanner := bufio.NewScanner(response.Body)
			count := 0
			checkpoint := false
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "id: ") {
					count++
				}
				if line == "event: stream_ready" {
					checkpoint = true
					if !scanner.Scan() || scanner.Text() != fmt.Sprintf("data: {\"after_id\":%d}", ids[len(ids)-1]) {
						t.Fatal("wrong replay cursor", scanner.Text())
					}
					break
				}
			}
			if !checkpoint || count != len(ids)-skip {
				t.Fatalf("checkpoint=%v, events=%d want %d, scan=%v", checkpoint, count, len(ids)-skip, scanner.Err())
			}
		})
	}
}

type replayRecorder struct {
	*httptest.ResponseRecorder
	onFlush func()
}

func (w *replayRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.onFlush()
}

func TestReplayBoundaryPrecedesNewEventsEvenInSamePage(t *testing.T) {
	for _, history := range []int{0, 205} {
		t.Run(fmt.Sprint(history), func(t *testing.T) {
			srv, db, request := setupTestServer(t)
			defer db.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			task := &core.Task{ID: "boundary-task", ProjectID: "proj_botsteam", AssignedEmployeeID: "bot_frontend", Title: "Boundary", Mode: core.ModeDirect}
			if err := db.CreateTask(ctx, task); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < history; i++ {
				if _, err := db.RecordEvent(ctx, task.ID, "run", "text_delta", "historical"); err != nil {
					t.Fatal(err)
				}
			}
			writer := &replayRecorder{ResponseRecorder: httptest.NewRecorder()}
			inserted := false
			writer.onFlush = func() {
				if !inserted {
					inserted = true
					for i := 0; i < 205; i++ {
						if _, err := db.RecordEvent(ctx, task.ID, "run", "text_delta", "live"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if strings.Contains(writer.Body.String(), `"payload":"live"`) {
					cancel()
				}
			}
			srv.ServeHTTP(writer, request(http.MethodGet, "/api/events?project_id=proj_botsteam", nil).WithContext(ctx))
			body := writer.Body.String()
			marker := strings.Index(body, "event: stream_ready")
			live := strings.Index(body, `"payload":"live"`)
			if marker < 0 || live < marker || strings.Count(body[:marker], "id: ") != history || strings.Count(body, "event: stream_ready") != 1 {
				t.Fatalf("incorrect replay boundary: marker=%d live=%d history=%d body=%s", marker, live, history, body)
			}
		})
	}
}
