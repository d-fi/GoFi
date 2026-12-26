package request

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/d-fi/GoFi/logger"
	"github.com/d-fi/GoFi/utils"
	"github.com/hashicorp/golang-lru/v2/expirable"
)

const (
	cacheSize = 1000
	cacheTTL  = 60 * time.Minute
)

var cache = expirable.NewLRU[string, []byte](cacheSize, nil, cacheTTL)
var publicAPIBaseURL = "https://api.deezer.com"
var webGatewayURL = "https://www.deezer.com/ajax/gw-light.php"

func checkResponse(data []byte) (json.RawMessage, error) {
	logger.Debug("Checking API response")
	if isHTMLBody(data) {
		logger.Debug("Gateway returned an HTML page instead of JSON")
		return nil, fmt.Errorf("deezer gateway returned an HTML page, the request may be blocked")
	}
	var apiResponse APIResponse
	if err := json.Unmarshal(data, &apiResponse); err != nil {
		logger.Debug("Failed to unmarshal API response: %v", err)
		return nil, fmt.Errorf("failed to unmarshal API response: %v", err)
	}

	switch errVal := apiResponse.Error.(type) {
	case string:
		logger.Debug("API error: %s", errVal)
		return nil, fmt.Errorf("API error: %s", errVal)
	case map[string]any:
		var errorMessage strings.Builder
		for key, value := range errVal {
			fmt.Fprintf(&errorMessage, "%s: %v, ", key, value)
		}
		logger.Debug("API error: %v", errorMessage.String())
		return nil, fmt.Errorf("API error: %v", errorMessage.String())
	}

	logger.Debug("API response checked successfully")
	return apiResponse.Results, nil
}

func Request(body map[string]any, method string) ([]byte, error) {
	cacheKey := method + ":" + fmt.Sprintf("%v", body)
	if cachedData, ok := cache.Get(cacheKey); ok && len(cachedData) > 0 {
		logger.Debug("Cache hit for request with method: %s", method)
		return cachedData, nil
	}

	logger.Debug("Making request with method: %s", method)
	resp, err := Client.R().
		SetBody(body).
		SetQueryParam("method", method).
		Post("/gateway.php")

	if err != nil {
		logger.Debug("Failed to make request: %v", err)
		return nil, err
	}

	responseBody := resp.Body()
	if isHTMLBody(responseBody) {
		logger.Debug("Legacy gateway returned an HTML page, retrying via web gateway: %s", method)
		if fallbackBody, fallbackErr := gatewayWebRequest(method, body); fallbackErr == nil {
			responseBody = fallbackBody
		} else {
			logger.Debug("Web gateway fallback failed: %v", fallbackErr)
		}
	}
	results, err := checkResponse(responseBody)
	if err != nil {
		logger.Debug("Error in response: %v", err)
		return nil, err
	}

	cache.Add(cacheKey, results)
	logger.Debug("Request successful, response cached")
	return results, nil
}

func RequestGet(method string, params map[string]any, key ...string) ([]byte, error) {
	queryParams := utils.ConvertToQueryParams(params)
	cacheKeyPart := "get_request"
	if len(key) > 0 && key[0] != "" {
		cacheKeyPart = key[0]
	} else if encodedParams := encodeQueryParams(queryParams); encodedParams != "" {
		cacheKeyPart = encodedParams
	}
	cacheKey := method + ":" + cacheKeyPart
	if cachedData, ok := cache.Get(cacheKey); ok && len(cachedData) > 0 {
		logger.Debug("Cache hit for GET request with method: %s", method)
		return cachedData, nil
	}

	logger.Debug("Making GET request with method: %s", method)
	resp, err := Client.R().
		SetQueryParams(queryParams).
		SetQueryParam("method", method).
		Get("/gateway.php")

	if err != nil {
		logger.Debug("Failed to make GET request: %v", err)
		return nil, err
	}

	responseBody := resp.Body()
	if isHTMLBody(responseBody) {
		logger.Debug("Legacy gateway returned an HTML page, retrying via web gateway: %s", method)
		if fallbackBody, fallbackErr := gatewayWebRequest(method, nil); fallbackErr == nil {
			responseBody = fallbackBody
		} else {
			logger.Debug("Web gateway fallback failed: %v", fallbackErr)
		}
	}
	results, err := checkResponse(responseBody)
	if err != nil {
		logger.Debug("Error in GET response: %v", err)
		return nil, err
	}

	cache.Add(cacheKey, results)
	logger.Debug("GET request successful, response cached")
	return results, nil
}

func encodeQueryParams(params map[string]string) string {
	values := url.Values{}
	for key, value := range params {
		values.Set(key, value)
	}
	return values.Encode()
}

func RequestPublicApi(slug string) ([]byte, error) {
	if cachedData, ok := cache.Get(slug); ok && len(cachedData) > 0 {
		logger.Debug("Cache hit for public API request: %s", slug)
		return cachedData, nil
	}

	logger.Debug("Making public API request: %s", slug)
	resp, err := PublicClient.R().Get(publicAPIBaseURL + slug)
	if err != nil {
		logger.Debug("Failed to make public API request: %v", err)
		return nil, err
	}

	results := resp.Body()
	if isHTMLBody(results) {
		logger.Debug("Public API returned an HTML page: %s", resp.Status())
		return nil, fmt.Errorf("deezer public API returned an HTML page for %s, the request may be blocked (%s)", slug, resp.Status())
	}
	var errorResponse PublicAPIResponseError
	if err := json.Unmarshal(results, &errorResponse); err == nil {
		if errorResponse.Error.Type != "" {
			logger.Debug("API error: %s - %s (Code: %d)", errorResponse.Error.Type, errorResponse.Error.Message, errorResponse.Error.Code)
			return nil, fmt.Errorf("API error: %s - %s (Code: %d)", errorResponse.Error.Type, errorResponse.Error.Message, errorResponse.Error.Code)
		}
	}
	if resp.StatusCode() < http.StatusOK || resp.StatusCode() >= http.StatusMultipleChoices {
		logger.Debug("Public API request failed: %s", resp.Status())
		return nil, fmt.Errorf("public API request failed: %s", resp.Status())
	}

	cache.Add(slug, results)
	logger.Debug("Public API request successful, response cached")
	return results, nil
}

// isHTMLBody reports whether the payload looks like an HTML document instead
// of a JSON API response, which usually means Deezer's edge served a block or
// challenge page.
func isHTMLBody(data []byte) bool {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	return len(trimmed) > 0 && trimmed[0] == '<'
}

// gatewayWebRequest retries a gateway call through the web gateway at
// www.deezer.com, which takes a different edge path than the legacy mobile
// gateway and often still responds when the mobile gateway is blocked.
func gatewayWebRequest(method string, body map[string]any) ([]byte, error) {
	resp, err := Client.R().
		SetBody(body).
		SetQueryParam("method", method).
		SetQueryParam("api_version", "1.0").
		SetQueryParam("api_token", "null").
		Post(webGatewayURL)
	if err != nil {
		return nil, err
	}
	if isHTMLBody(resp.Body()) {
		return nil, fmt.Errorf("web gateway returned an HTML page for %s", method)
	}
	return resp.Body(), nil
}
