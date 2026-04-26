package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"
)

type PaymentClient struct {
	httpClient *http.Client
	url        string
	maxRetries int
	baseDelay  time.Duration
	maxDelay   time.Duration
}

func IsRetryable(resp *http.Response, err error) bool {
	if err != nil {
		return true
	}
	if resp == nil {
		return true
	}
	switch resp.StatusCode {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

func CalculateBackoff(attempt int, baseDelay, maxDelay time.Duration) time.Duration {
	backoff := baseDelay * time.Duration(math.Pow(2, float64(attempt)))
	if backoff > maxDelay {
		backoff = maxDelay
	}
	jitter := time.Duration(rand.Int63n(int64(backoff)))
	return jitter
}

func (c *PaymentClient) ExecutePayment(ctx context.Context, payload string) (*http.Response, []byte, error) {
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, strings.NewReader(payload))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if !IsRetryable(resp, err) {
			if err != nil {
				return nil, nil, err
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			fmt.Printf("Attempt %d: Success!\n", attempt+1)
			return resp, body, nil
		}

		if err == nil {
			resp.Body.Close()
			lastErr = fmt.Errorf("server returned status %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		if attempt == c.maxRetries-1 {
			break
		}

		delay := CalculateBackoff(attempt, c.baseDelay, c.maxDelay)
		fmt.Printf("Attempt %d failed (%v): waiting %v...\n", attempt+1, lastErr, delay)

		select {
		case <-time.After(delay):
		case <-ctx.Done():
			fmt.Println("Context canceled, aborting retries")
			return nil, nil, ctx.Err()
		}
	}

	return nil, nil, fmt.Errorf("payment failed after %d attempts: %w", c.maxRetries, lastErr)
}

func main() {
	rand.Seed(time.Now().UnixNano())

	var counter int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&counter, 1)
		fmt.Printf("  [server] received request #%d\n", n)
		if n <= 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"error":"service unavailable"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"success"}`))
	}))
	defer server.Close()

	client := &PaymentClient{
		httpClient: &http.Client{Timeout: 3 * time.Second},
		url:        server.URL,
		maxRetries: 5,
		baseDelay:  500 * time.Millisecond,
		maxDelay:   5 * time.Second,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	fmt.Println("=== Starting payment ===")
	resp, body, err := client.ExecutePayment(ctx, `{"amount":1000,"currency":"USD"}`)
	if err != nil {
		fmt.Printf("Final error: %v\n", err)
		return
	}
	fmt.Printf("Final response: status=%d body=%s\n", resp.StatusCode, string(body))
}
