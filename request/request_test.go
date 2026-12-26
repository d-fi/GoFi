package request

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestGetCacheKeyIncludesParams(t *testing.T) {
	previousClient := Client
	previousCache := cache
	t.Cleanup(func() {
		Client = previousClient
		cache = previousCache
	})

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/gateway.php", r.URL.Path)
		assert.Equal(t, "test_method", r.URL.Query().Get("method"))
		requests++
		_, err := fmt.Fprintf(w, `{"error":[],"results":{"page":%q}}`, r.URL.Query().Get("page"))
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	Client = resty.New().SetBaseURL(server.URL)
	cache = expirable.NewLRU[string, []byte](cacheSize, nil, cacheTTL)

	first, err := RequestGet("test_method", map[string]any{"page": 1})
	require.NoError(t, err)
	second, err := RequestGet("test_method", map[string]any{"page": 2})
	require.NoError(t, err)
	again, err := RequestGet("test_method", map[string]any{"page": 1})
	require.NoError(t, err)

	assert.JSONEq(t, `{"page":"1"}`, string(first))
	assert.JSONEq(t, `{"page":"2"}`, string(second))
	assert.Equal(t, string(first), string(again))
	assert.Equal(t, 2, requests)
}

func TestRequestPublicApiDoesNotCacheHTTPError(t *testing.T) {
	previousClient := Client
	previousPublicClient := PublicClient
	previousCache := cache
	previousPublicApiBaseURL := publicAPIBaseURL
	t.Cleanup(func() {
		Client = previousClient
		PublicClient = previousPublicClient
		cache = previousCache
		publicAPIBaseURL = previousPublicApiBaseURL
	})

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/album/1", r.URL.Path)
		requests++
		if requests == 1 {
			http.Error(w, "blocked", http.StatusForbidden)
			return
		}
		_, err := fmt.Fprint(w, `{"id":1}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	Client = resty.New()
	PublicClient = resty.New()
	cache = expirable.NewLRU[string, []byte](cacheSize, nil, cacheTTL)
	publicAPIBaseURL = server.URL

	_, err := RequestPublicApi("/album/1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "403 Forbidden")

	body, err := RequestPublicApi("/album/1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1}`, string(body))
	assert.Equal(t, 2, requests)
}

func TestRequestPublicApiRetriesTransient403(t *testing.T) {
	previousPublicClient := PublicClient
	previousCache := cache
	previousPublicApiBaseURL := publicAPIBaseURL
	t.Cleanup(func() {
		PublicClient = previousPublicClient
		cache = previousCache
		publicAPIBaseURL = previousPublicApiBaseURL
	})

	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests == 1 {
			http.Error(w, "blocked", http.StatusForbidden)
			return
		}
		_, err := fmt.Fprint(w, `{"id":1}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(server.Close)

	PublicClient = resty.New().
		SetRetryCount(2).
		SetRetryWaitTime(time.Millisecond).
		SetRetryMaxWaitTime(10 * time.Millisecond).
		AddRetryCondition(RetryOnTransientFailure)
	cache = expirable.NewLRU[string, []byte](cacheSize, nil, cacheTTL)
	publicAPIBaseURL = server.URL

	body, err := RequestPublicApi("/album/1")
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1}`, string(body))
	assert.Equal(t, 2, requests)
}

func TestRequestFallsBackToWebGatewayOnHTML(t *testing.T) {
	previousClient := Client
	previousCache := cache
	t.Cleanup(func() {
		Client = previousClient
		cache = previousCache
	})

	legacyRequests := 0
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyRequests++
		_, err := fmt.Fprint(w, "<html>blocked by edge</html>")
		assert.NoError(t, err)
	}))
	t.Cleanup(legacy.Close)

	webRequests := 0
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webRequests++
		assert.Equal(t, "/ajax/gw-light.php", r.URL.Path)
		assert.Equal(t, "song.getLyrics", r.URL.Query().Get("method"))
		_, err := fmt.Fprint(w, `{"error":[],"results":{"lyrics":"ok"}}`)
		assert.NoError(t, err)
	}))
	t.Cleanup(web.Close)

	Client = resty.New().SetBaseURL(legacy.URL)
	// Point the web gateway fallback host at the test server.
	originalWebGateway := webGatewayURL
	webGatewayURL = web.URL + "/ajax/gw-light.php"
	t.Cleanup(func() { webGatewayURL = originalWebGateway })

	cache = expirable.NewLRU[string, []byte](cacheSize, nil, cacheTTL)

	results, err := Request(map[string]any{"sng_id": "3135556"}, "song.getLyrics")
	require.NoError(t, err)
	assert.JSONEq(t, `{"lyrics":"ok"}`, string(results))
	assert.Equal(t, 1, legacyRequests)
	assert.Equal(t, 1, webRequests)
}

func TestEncodeQueryParamsIsStable(t *testing.T) {
	params := map[string]string{"b": "2", "a": "1"}

	assert.Equal(t, "a=1&b=2", encodeQueryParams(params))
}
