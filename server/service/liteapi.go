package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/rs/zerolog"
)

const (
	defaultBaseURL = "https://api.liteapi.travel/v3.0/data/hotels/semantic-search"
)

type Hotel struct {
	ID        interface{} `json:"id"`
	Name      string      `json:"name"`
	City      string      `json:"city"`
	MainPhoto string      `json:"main_photo"`
}

type SearchResponse struct {
	Data []Hotel `json:"data"`
}

type LiteService struct {
	apiKey  string
	baseURL string
	client  *http.Client
	logger  zerolog.Logger
}

func NewLiteService(apiKey string, logger zerolog.Logger) *LiteService {
	return &LiteService{
		apiKey:  apiKey,
		baseURL: defaultBaseURL,
		client:  &http.Client{Timeout: 10 * time.Second},
		logger:  logger,
	}
}

func (s *LiteService) SearchHotels(query string) ([]Hotel, error) {
	s.logger.Info().Str("query", query).Msg("Searching hotels via LiteAPI")
	params := url.Values{}
	params.Add("query", query)
	params.Add("limit", "5") // Limit to 5 results
	params.Add("min_rating", "0")

	reqURL := fmt.Sprintf("%s?%s", s.baseURL, params.Encode())
	req, err := http.NewRequest("GET", reqURL, nil)
	if err != nil {
		s.logger.Error().Err(err).Msg("Failed to create request")
		return nil, err
	}

	req.Header.Set("X-API-Key", s.apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		s.logger.Error().Err(err).Msg("LiteAPI request failed")
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		err := fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, string(body))
		s.logger.Error().Err(err).Int("status_code", resp.StatusCode).Msg("LiteAPI error response")
		return nil, err
	}

	var searchResp SearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		s.logger.Error().Err(err).Msg("Failed to decode response")
		return nil, err
	}

	s.logger.Info().Int("count", len(searchResp.Data)).Msg("Found hotels")
	return searchResp.Data, nil
}
