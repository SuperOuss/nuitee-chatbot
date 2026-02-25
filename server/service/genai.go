package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/generative-ai-go/genai"
	"github.com/rs/zerolog"
	"google.golang.org/api/option"
)

type GenAIService struct {
	client         *genai.Client
	apiKey         string
	model          string
	liteService    *LiteService
	scraperService *ScraperService
	logger         zerolog.Logger
}

func NewGenAIService(ctx context.Context, apiKey string, liteService *LiteService, scraperService *ScraperService, logger zerolog.Logger) (*GenAIService, error) {
	client, err := genai.NewClient(ctx, option.WithAPIKey(apiKey))
	if err != nil {
		return nil, err
	}

	return &GenAIService{
		client:         client,
		apiKey:         apiKey,
		model:          "gemini-2.5-flash", // Updated to a model known to support tools well
		liteService:    liteService,
		scraperService: scraperService,
		logger:         logger,
	}, nil
}

func (s *GenAIService) Close() {
	if s.client != nil {
		s.client.Close()
	}
}

// REST API Structures for Manual Call
type GenerateContentRequest struct {
	Contents []Content `json:"contents"`
	Tools    []Tool    `json:"tools,omitempty"`
}

type Content struct {
	Parts []Part `json:"parts"`
	Role  string `json:"role,omitempty"`
}

type Part struct {
	Text         string        `json:"text,omitempty"`
	FunctionCall *FunctionCall `json:"functionCall,omitempty"`
}

type Tool struct {
	FunctionDeclarations []FunctionDeclaration `json:"function_declarations,omitempty"`
	GoogleSearch         *struct{}             `json:"google_search,omitempty"`
}

type FunctionDeclaration struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Parameters  interface{} `json:"parameters,omitempty"`
}

type FunctionCall struct {
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args"`
}

type DateRange struct {
	Checkin  string `json:"checkin,omitempty"`
	Checkout string `json:"checkout,omitempty"`
}

// GenerateResponse uses the REST API directly to enable Google Search grounding
func (s *GenAIService) GenerateResponse(ctx context.Context, prompt string, currentCheckin string, currentCheckout string) (string, []map[string]interface{}, *DateRange, error) {
	// Build system prompt with date context
	systemPrompt := "You are a helpful travel agent chatbot. Your role is to assist users with travel-related inquiries, such as finding hotels, planning trips, and providing travel advice.\n\n"
	systemPrompt += "IMPORTANT: The user has date picker UI elements at the top of the chat interface for check-in and check-out dates. BOTH dates MUST be selected before you can provide hotel search results or city-specific travel information.\n\n"

	if currentCheckin != "" && currentCheckout != "" {
		systemPrompt += fmt.Sprintf("Current selected dates - Check-in: %s, Check-out: %s\n", currentCheckin, currentCheckout)
		systemPrompt += "You can use these dates when searching for hotels or providing travel information.\n\n"
	} else {
		systemPrompt += "Check-in and check-out dates have not been selected yet.\n"
		systemPrompt += "If the user asks about hotels, cities, or travel destinations, you MUST politely ask them to select both check-in and check-out dates using the date pickers at the top of the interface, OR extract the dates from their message if they mention them.\n"
		systemPrompt += "You should guide users to use the date picker elements, but also be helpful and extract dates if they mention them in natural language (e.g., 'I want to check in on March 15th and check out on March 20th', 'hotels from next Friday to Monday', etc.).\n\n"
	}

	systemPrompt += "If the user mentions dates in their message, use the extract_dates function to extract and convert them to YYYY-MM-DD format. For relative dates like 'tomorrow', 'next Friday', 'in 3 days', convert them to absolute dates based on today's date. Respond naturally while acknowledging the dates. The system will automatically update the date pickers. Always look for both check-in and check-out dates.\n"
	systemPrompt += fmt.Sprintf("Today's date is: %s\n", time.Now().Format("2006-01-02"))

	// Construct the request payload
	reqBody := GenerateContentRequest{
		Contents: []Content{
			{
				Parts: []Part{
					{Text: systemPrompt},
					{Text: prompt},
				},
			},
		},
		Tools: []Tool{
			{
				FunctionDeclarations: []FunctionDeclaration{
					{
						Name:        "search_hotels",
						Description: "Search for hotels based on user query",
						Parameters: map[string]interface{}{
							"type": "OBJECT",
							"properties": map[string]interface{}{
								"query": map[string]interface{}{
									"type":        "STRING",
									"description": "The search query for hotels (e.g., 'hotels in London', 'cheap hotels in Paris')",
								},
							},
							"required": []string{"query"},
						},
					},
					{
						Name:        "extract_dates",
						Description: "Extract check-in and check-out dates from user message. Use this when the user mentions dates in natural language (e.g., 'next Friday', 'March 15th', 'tomorrow', 'in 3 days', etc.). Convert relative dates to absolute dates in YYYY-MM-DD format.",
						Parameters: map[string]interface{}{
							"type": "OBJECT",
							"properties": map[string]interface{}{
								"checkin": map[string]interface{}{
									"type":        "STRING",
									"description": "Check-in date in YYYY-MM-DD format. Convert relative dates (e.g., 'tomorrow', 'next Friday') to absolute dates.",
								},
								"checkout": map[string]interface{}{
									"type":        "STRING",
									"description": "Check-out date in YYYY-MM-DD format. Convert relative dates to absolute dates. Must be after check-in date.",
								},
							},
							"required": []string{},
						},
					},
				},
			},
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", nil, nil, err
	}

	// Note: We always let Gemini process the message first to allow it to extract dates
	// Only block if dates are still missing AFTER processing

	// Make HTTP Request
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", s.model, s.apiKey)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewBuffer(payload))
	if err != nil {
		return "", nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		s.logger.Error().Str("body", string(body)).Int("status", resp.StatusCode).Msg("Gemini API Error")
		return "", nil, nil, fmt.Errorf("gemini api error: %s", body)
	}

	// Decode Response (simplified for demonstration, needs full struct for robustness)
	// We'll use a map to decode generic structure first
	var respData map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&respData); err != nil {
		return "", nil, nil, err
	}

	// Extract candidates
	candidates, ok := respData["candidates"].([]interface{})
	if !ok || len(candidates) == 0 {
		return "", nil, nil, fmt.Errorf("no candidates in response")
	}

	firstCandidate := candidates[0].(map[string]interface{})
	content := firstCandidate["content"].(map[string]interface{})
	parts := content["parts"].([]interface{})

	var resultText string
	var hotelsResult []map[string]interface{}
	var parsedDates *DateRange

	// Try to extract dates from prompt if not already set
	if currentCheckin == "" || currentCheckout == "" {
		parsedDates = extractDatesFromText(prompt)
	}

	// Iterate parts to find function calls or text
	for _, p := range parts {
		partMap := p.(map[string]interface{})

		// Check for Function Call
		if fc, ok := partMap["functionCall"].(map[string]interface{}); ok {
			fnName := fc["name"].(string)

			// Handle date extraction function call
			if fnName == "extract_dates" {
				args := fc["args"].(map[string]interface{})
				checkinStr, checkinOk := args["checkin"].(string)
				checkoutStr, checkoutOk := args["checkout"].(string)

				if checkinOk || checkoutOk {
					if parsedDates == nil {
						parsedDates = &DateRange{}
					}
					if checkinOk && checkinStr != "" {
						// Validate the date format
						if _, err := time.Parse("2006-01-02", checkinStr); err == nil {
							parsedDates.Checkin = checkinStr
							s.logger.Info().Str("checkin", checkinStr).Msg("AI extracted check-in date")
						}
					}
					if checkoutOk && checkoutStr != "" {
						// Validate the date format
						if _, err := time.Parse("2006-01-02", checkoutStr); err == nil {
							parsedDates.Checkout = checkoutStr
							s.logger.Info().Str("checkout", checkoutStr).Msg("AI extracted check-out date")
						}
					}
					// Add confirmation message if dates were extracted
					if parsedDates.Checkin != "" || parsedDates.Checkout != "" {
						if resultText == "" {
							if parsedDates.Checkin != "" && parsedDates.Checkout != "" {
								checkinFormatted, _ := time.Parse("2006-01-02", parsedDates.Checkin)
								checkoutFormatted, _ := time.Parse("2006-01-02", parsedDates.Checkout)
								resultText = fmt.Sprintf("Perfect! I've set your check-in date to %s and check-out date to %s. ",
									checkinFormatted.Format("January 2, 2006"),
									checkoutFormatted.Format("January 2, 2006"))
							} else if parsedDates.Checkin != "" {
								checkinFormatted, _ := time.Parse("2006-01-02", parsedDates.Checkin)
								resultText = fmt.Sprintf("Great! I've set your check-in date to %s. ",
									checkinFormatted.Format("January 2, 2006"))
							} else if parsedDates.Checkout != "" {
								checkoutFormatted, _ := time.Parse("2006-01-02", parsedDates.Checkout)
								resultText = fmt.Sprintf("Great! I've set your check-out date to %s. ",
									checkoutFormatted.Format("January 2, 2006"))
							}
						}
					}
				}
				continue // Don't process this as text (we handle it above)
			}

			if fnName == "search_hotels" {
				args := fc["args"].(map[string]interface{})
				query := args["query"].(string)

				s.logger.Info().Str("query", query).Msg("Calling search_hotels tool")

				// Execute Tool
				hotels, err := s.liteService.SearchHotels(query)
				if err != nil {
					s.logger.Error().Err(err).Msg("LiteAPI failed")
					return "Sorry, I couldn't find any hotels.", nil, nil, nil
				}

				// Scrape Prices (Best Effort)
				// We keep the scraping logic here as it provides specific structured data
				hotelsList := make([]map[string]interface{}, len(hotels))
				var wg sync.WaitGroup

				for i, h := range hotels {
					hotelsList[i] = map[string]interface{}{
						"id":         h.ID,
						"name":       h.Name,
						"city":       h.City,
						"main_photo": h.MainPhoto,
					}

					wg.Add(1)
					go func(idx int, hotel Hotel) {
						defer wg.Done()
						prices, searchURL, err := s.scraperService.ScrapeHotelPrices(ctx, hotel.Name, hotel.City)
						if err == nil {
							// Convert prices map for JSON
							pMap := make(map[string]interface{})
							for k, v := range prices {
								pMap[k] = v
							}
							hotelsList[idx]["prices"] = pMap
						}
						hotelsList[idx]["search_url"] = searchURL
					}(i, h)
				}
				wg.Wait()
				hotelsResult = hotelsList

				// Return a summary message
				resultText = fmt.Sprintf("I found %d hotels for you in %s. Checking prices...", len(hotels), query)
				// In a real multi-turn REST implementation, we'd send this result back to Gemini
				// to generate the final text. For this demo, we return the hotels list directly.
				return resultText, hotelsResult, parsedDates, nil
			}
		}

		// Check for Text
		if text, ok := partMap["text"].(string); ok {
			resultText += text
		}
	}

	// If we didn't extract dates earlier, try to extract from the response text
	if parsedDates == nil || parsedDates.Checkin == "" || parsedDates.Checkout == "" {
		extractedDates := extractDatesFromText(resultText + " " + prompt)
		if extractedDates != nil && (extractedDates.Checkin != "" || extractedDates.Checkout != "") {
			if parsedDates == nil {
				parsedDates = &DateRange{}
			}
			if extractedDates.Checkin != "" && parsedDates.Checkin == "" {
				parsedDates.Checkin = extractedDates.Checkin
			}
			if extractedDates.Checkout != "" && parsedDates.Checkout == "" {
				parsedDates.Checkout = extractedDates.Checkout
			}
		}
	}

	// After processing, if user asked about hotels but dates are still missing, add a reminder
	if (parsedDates == nil || parsedDates.Checkin == "" || parsedDates.Checkout == "") && currentCheckin == "" && currentCheckout == "" {
		searchKeywords := []string{"hotel", "city", "accommodation", "place to stay", "where to stay", "find", "search", "recommend"}
		for _, keyword := range searchKeywords {
			if contains(prompt, keyword) {
				// If resultText is empty or very short, add date reminder
				if resultText == "" || len(resultText) < 50 {
					resultText = "I'd be happy to help you find hotels! Please select both your check-in and check-out dates using the date pickers at the top of the chat interface, or mention your travel dates in your message. Once you've selected both dates, I can search for hotels and provide specific recommendations for your trip."
				} else {
					// Add reminder to existing message
					resultText += " Please note: I'll need both check-in and check-out dates to search for hotels. You can select them using the date pickers above or mention them in your message."
				}
				break
			}
		}
	}

	return resultText, nil, parsedDates, nil
}

// Helper function to check if a string contains a substring (case-insensitive)
func contains(s, substr string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(substr))
}

// extractDatesFromText tries to extract check-in and check-out dates in YYYY-MM-DD format from text
func extractDatesFromText(text string) *DateRange {
	// Common date patterns - use global flag to find all matches
	patterns := []string{
		`(\d{4})-(\d{2})-(\d{2})`,     // YYYY-MM-DD
		`(\d{1,2})/(\d{1,2})/(\d{4})`, // MM/DD/YYYY
		`(\d{1,2})-(\d{1,2})-(\d{4})`, // MM-DD-YYYY
		`(January|February|March|April|May|June|July|August|September|October|November|December)\s+(\d{1,2}),?\s+(\d{4})`, // Month DD, YYYY
		`(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+(\d{1,2}),?\s+(\d{4})`,                                    // MMM DD, YYYY
	}

	monthMap := map[string]string{
		"january": "01", "february": "02", "march": "03", "april": "04",
		"may": "05", "june": "06", "july": "07", "august": "08",
		"september": "09", "october": "10", "november": "11", "december": "12",
		"jan": "01", "feb": "02", "mar": "03", "apr": "04",
		"jun": "06", "jul": "07", "aug": "08",
		"sep": "09", "oct": "10", "nov": "11", "dec": "12",
	}

	var foundDates []string

	// Extract all dates from text
	for i, pattern := range patterns {
		re := regexp.MustCompile(`(?i)` + pattern)
		allMatches := re.FindAllStringSubmatch(text, -1)
		for _, matches := range allMatches {
			var dateStr string
			if i == 0 {
				// YYYY-MM-DD
				dateStr = matches[0]
			} else if i == 1 || i == 2 {
				// MM/DD/YYYY or MM-DD-YYYY
				month := matches[1]
				day := matches[2]
				year := matches[3]
				if len(month) == 1 {
					month = "0" + month
				}
				if len(day) == 1 {
					day = "0" + day
				}
				dateStr = year + "-" + month + "-" + day
			} else if i == 3 || i == 4 {
				// Month DD, YYYY or MMM DD, YYYY
				monthName := matches[1]
				day := matches[2]
				year := matches[3]
				month, ok := monthMap[strings.ToLower(monthName)]
				if ok {
					if len(day) == 1 {
						day = "0" + day
					}
					dateStr = year + "-" + month + "-" + day
				}
			}

			// Validate date format
			if dateStr != "" {
				if _, err := time.Parse("2006-01-02", dateStr); err == nil {
					// Avoid duplicates
					isDuplicate := false
					for _, d := range foundDates {
						if d == dateStr {
							isDuplicate = true
							break
						}
					}
					if !isDuplicate {
						foundDates = append(foundDates, dateStr)
					}
				}
			}
		}
	}

	// Sort dates chronologically
	if len(foundDates) > 0 {
		// Simple sort - parse and compare
		for i := 0; i < len(foundDates)-1; i++ {
			for j := i + 1; j < len(foundDates); j++ {
				t1, _ := time.Parse("2006-01-02", foundDates[i])
				t2, _ := time.Parse("2006-01-02", foundDates[j])
				if t1.After(t2) {
					foundDates[i], foundDates[j] = foundDates[j], foundDates[i]
				}
			}
		}

		result := &DateRange{}
		if len(foundDates) >= 1 {
			result.Checkin = foundDates[0]
		}
		if len(foundDates) >= 2 {
			result.Checkout = foundDates[1]
		} else if len(foundDates) == 1 {
			// If only one date found, assume it's check-in
			result.Checkin = foundDates[0]
		}
		return result
	}

	return nil
}
