package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusProcessing Status = "processing"
	StatusCompleted  Status = "completed"
)

type CachedResponse struct {
	Status     Status
	StatusCode int
	Body       []byte
}

type Store struct {
	mu   sync.Mutex
	data map[string]*CachedResponse
}

func NewStore() *Store {
	return &Store{data: make(map[string]*CachedResponse)}
}

func (s *Store) GetOrStart(key string) (*CachedResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.data[key]; ok {
		return existing, false
	}
	s.data[key] = &CachedResponse{Status: StatusProcessing}
	return nil, true
}

func (s *Store) Get(key string) (*CachedResponse, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.data[key]
	return r, ok
}

func (s *Store) Finish(key string, status int, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, ok := s.data[key]; ok {
		r.Status = StatusCompleted
		r.StatusCode = status
		r.Body = body
	} else {
		s.data[key] = &CachedResponse{
			Status:     StatusCompleted,
			StatusCode: status,
			Body:       body,
		}
	}
}

func IdempotencyMiddleware(store *Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			http.Error(w, "Idempotency-Key header required", http.StatusBadRequest)
			return
		}

		existing, started := store.GetOrStart(key)
		if !started {
			if existing.Status == StatusCompleted {
				fmt.Printf("[middleware] key=%s -> returning cached response (200)\n", key)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(existing.StatusCode)
				w.Write(existing.Body)
				return
			}
			fmt.Printf("[middleware] key=%s -> 409 Conflict (in progress)\n", key)
			http.Error(w, "Duplicate request in progress", http.StatusConflict)
			return
		}

		fmt.Printf("[middleware] key=%s -> processing started\n", key)
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, r)

		body := recorder.Body.Bytes()
		store.Finish(key, recorder.Code, body)
		fmt.Printf("[middleware] key=%s -> processing completed\n", key)

		for k, vals := range recorder.Header() {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(recorder.Code)
		w.Write(body)
	})
}

func paymentHandler(w http.ResponseWriter, r *http.Request) {
	fmt.Println("[handler] heavy work started (sleep 2s)")
	time.Sleep(2 * time.Second)

	resp := map[string]interface{}{
		"status":         "paid",
		"amount":         1000,
		"transaction_id": "uuid-" + uuid.New().String(),
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(resp)
	fmt.Println("[handler] heavy work finished")
}

func main() {
	store := NewStore()
	handler := IdempotencyMiddleware(store, http.HandlerFunc(paymentHandler))
	server := httptest.NewServer(handler)
	defer server.Close()

	idempotencyKey := uuid.New().String()
	fmt.Printf("Using Idempotency-Key: %s\n\n", idempotencyKey)

	const concurrent = 7
	var wg sync.WaitGroup

	fmt.Printf("=== Sending %d concurrent requests with the same key ===\n", concurrent)
	for i := 0; i < concurrent; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, server.URL+"/pay", nil)
			req.Header.Set("Idempotency-Key", idempotencyKey)

			start := time.Now()
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				fmt.Printf("[client #%d] error: %v\n", idx, err)
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			fmt.Printf("[client #%d] status=%d (%.2fs) body=%s",
				idx, resp.StatusCode, time.Since(start).Seconds(), string(body))
			if len(body) > 0 && body[len(body)-1] != '\n' {
				fmt.Println()
			}
		}(i)
		time.Sleep(50 * time.Millisecond)
	}
	wg.Wait()

	fmt.Println("\n=== Sending one more request with the same key (after first finished) ===")
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/pay", nil)
	req.Header.Set("Idempotency-Key", idempotencyKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Printf("error: %v\n", err)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Printf("[late client] status=%d body=%s", resp.StatusCode, string(body))

	fmt.Println("\n=== Request without Idempotency-Key ===")
	req2, _ := http.NewRequest(http.MethodPost, server.URL+"/pay", nil)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		fmt.Printf("error: %v\n", err)
		return
	}
	defer resp2.Body.Close()
	body2, _ := io.ReadAll(resp2.Body)
	fmt.Printf("[no-key client] status=%d body=%s", resp2.StatusCode, string(body2))
}
