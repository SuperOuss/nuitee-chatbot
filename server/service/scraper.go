package service

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/rs/zerolog"
)

type ScraperService struct {
	logger zerolog.Logger
}

func NewScraperService(logger zerolog.Logger) *ScraperService {
	return &ScraperService{
		logger: logger,
	}
}

func (s *ScraperService) ScrapeHotelPrices(ctx context.Context, hotelName, cityName string) (map[string]string, string, error) {
	// Create a new context for scraping with a timeout
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	// Create a new allocator context for the browser
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true), // Set to false if you want to see the browser for debugging
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("enable-automation", false), // Avoids 'Chrome is being controlled by automated test software' bar
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.UserAgent("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/119.0.0.0 Safari/537.36"),
		chromedp.WindowSize(1920, 1080),
	)

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()

	// Create a new browser context
	ctx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()

	// We'll prioritize Booking.com direct scraping as per the "robust DIY solution"
	return s.scrapeBookingDirect(ctx, hotelName, cityName)
}

func (s *ScraperService) scrapeBookingDirect(ctx context.Context, hotelName, cityName string) (map[string]string, string, error) {
	// 1. Calculate dates (3 months from now, 1 night)
	// If no context dates are provided, we use a default future window to get indicative pricing
	now := time.Now()
	// Default: 3 months out, weekend if possible? Or just exactly 3 months
	checkIn := now.AddDate(0, 3, 0)
	// Ensure checkin is not in the past and simple logic
	checkOut := checkIn.AddDate(0, 0, 1)

	checkInStr := checkIn.Format("2006-01-02")
	checkOutStr := checkOut.Format("2006-01-02")

	// 2. Construct the URL
	// We use the direct search results URL
	query := fmt.Sprintf("%s %s", hotelName, cityName)

	params := url.Values{}
	params.Add("ss", query)
	params.Add("checkin", checkInStr)
	params.Add("checkout", checkOutStr)
	params.Add("group_adults", "2")
	params.Add("no_rooms", "1")
	params.Add("group_children", "0")
	params.Add("selected_currency", "USD")

	searchURL := fmt.Sprintf("https://www.booking.com/searchresults.html?%s", params.Encode())

	s.logger.Info().Str("url", searchURL).Msg("Scraping Booking.com Direct")

	var price string
	var hotelNameFound string

	// 3. Define selectors (using data-testid as requested)
	// Note: We take the first result
	cardSelector := `[data-testid="property-card"]`
	priceSelector := `[data-testid="price-and-discounted-price"]`
	titleSelector := `[data-testid="title"]`

	err := chromedp.Run(ctx,
		chromedp.Navigate(searchURL),
		// Wait for the property card to be visible
		chromedp.WaitVisible(cardSelector, chromedp.ByQuery),
		// Extract the price from the first card
		chromedp.Text(priceSelector, &price, chromedp.ByQuery),
		chromedp.Text(titleSelector, &hotelNameFound, chromedp.ByQuery),
	)

	prices := make(map[string]string)
	if err != nil {
		s.logger.Error().Err(err).Msg("Failed to scrape Booking.com")
		// Don't return error to keep flow going, just empty prices
		return prices, searchURL, nil
	}

	// Clean up price string
	price = strings.TrimSpace(price)
	if price != "" {
		prices["Booking.com"] = price
		s.logger.Info().Str("hotel", hotelNameFound).Str("price", price).Msg("Found Booking.com price")
	} else {
		s.logger.Info().Msg("Booking.com price element empty")
	}

	return prices, searchURL, nil
}

// Deprecated: Kept for reference or fallback
func (s *ScraperService) scrapeGoogle(ctx context.Context, hotelName, cityName string) (map[string]string, string, error) {
	// Construct the Google Travel search URL with dates
	// We set check-in to 3 months from now, for 1 night
	now := time.Now()
	checkIn := now.AddDate(0, 3, 0)
	checkOut := checkIn.AddDate(0, 0, 1)
	dateStr := fmt.Sprintf("%s %s", checkIn.Format("2006-01-02"), checkOut.Format("2006-01-02"))

	query := fmt.Sprintf("%s %s %s", hotelName, cityName, dateStr)
	// We add ap=ugEGcHJpY2Vz to force the "Prices" view, which is base64 for "prices" roughly
	searchURL := fmt.Sprintf("https://www.google.com/travel/search?q=%s&gl=us&hl=en&ap=ugEGcHJpY2Vz", url.QueryEscape(query))

	s.logger.Info().Str("url", searchURL).Msg("Scraping Google Travel")

	var prices map[string]string

	// Javascript to extract prices from Google Travel
	// We scan the page for price patterns and associated provider names.
	// This approach parses the visible text structure which is more robust than class-based selectors.
	extractJS := `
	(function() {
		const results = {};
		
		// Common OTA names and keywords to identify providers
		// This list helps us distinguish provider names from other text
		const knownProviders = [
			"Booking.com", "Expedia", "Hotels.com", "Agoda", 
			"Trip.com", "Priceline", "Travelocity", "Orbitz",
			"TripAdvisor", "Official Site", "Accor", "Marriott", 
			"Hilton", "Hyatt", "IHG", "Best Western", "VRBO", 
			"Hostelworld", "Kayak", "Skyscanner"
		];

		// Regex for currency (supports $, €, £, etc.)
		const priceRegex = /([$€£¥₹]\s?[\d,]+)/;
		
		// Helper to clean text
		const clean = (str) => str ? str.trim() : "";

		// Strategy: Find all elements that might contain pricing information
		// We look for rows or containers that have both a provider name and a price
		
		// 1. Get all leaf elements (elements with text but no child elements with text)
		// This is a simplification; iterating all elements is safer
		const allElements = document.querySelectorAll('*');
		
		for (const el of allElements) {
			// Skip elements that are not visible or irrelevant
			if (el.offsetParent === null) continue;

			// Check if this element directly contains a provider name
			// or if we can find a provider name nearby
			let text = clean(el.innerText);
			
			// If text is just a provider name, look for price in siblings or parent's other children
			const foundProvider = knownProviders.find(p => text.includes(p));
			
			if (foundProvider && !results[foundProvider]) {
				// We found a provider name. Now let's look for a price nearby.
				// We traverse up to a common container row (e.g., 3-4 levels) and search for a price within it.
				
				let parent = el.parentElement;
				let foundPrice = null;
				
				for (let i = 0; i < 4; i++) { // Go up 4 levels max
					if (!parent) break;
					
					// Get all text in this container
					const containerText = clean(parent.innerText);
					const match = containerText.match(priceRegex);
					
					if (match) {
						// Ensure the price is distinct from the provider name (not part of the same string unless valid)
						foundPrice = match[1];
						break;
					}
					parent = parent.parentElement;
				}
				
				if (foundPrice) {
					results[foundProvider] = foundPrice;
				}
			}
		}
		
		// Fallback: If structured search failed, try parsing the full page text for known patterns
		// (e.g. "Booking.com $120")
		if (Object.keys(results).length === 0) {
			const pageText = document.body.innerText.split('\n');
			for (let i = 0; i < pageText.length; i++) {
				const line = clean(pageText[i]);
				const provider = knownProviders.find(p => line.includes(p));
				if (provider && !results[provider]) {
					// Check this line and next few lines for price
					for (let j = 0; j < 3; j++) {
						if (i + j >= pageText.length) break;
						const checkLine = clean(pageText[i+j]);
						const match = checkLine.match(priceRegex);
						if (match) {
							results[provider] = match[1];
							break;
						}
					}
				}
			}
		}

		return results;
	})()
	`

	err := chromedp.Run(ctx,
		chromedp.Navigate(searchURL),
		// Wait for the "Prices" or general content to load.
		// Google Travel is heavy, give it a moment.
		chromedp.Sleep(5*time.Second),
		chromedp.Evaluate(extractJS, &prices),
	)

	if err != nil {
		s.logger.Error().Err(err).Msg("Failed to scrape Google Travel")
		return nil, searchURL, err
	}

	if len(prices) == 0 {
		s.logger.Info().Msg("No prices found on Google Travel page")
		// Initialize empty map to avoid nil
		prices = make(map[string]string)
	} else {
		s.logger.Info().Interface("prices", prices).Msg("Found prices on Google Travel")
	}

	return prices, searchURL, nil
}
