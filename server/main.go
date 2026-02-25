package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"server/service"

	"github.com/joho/godotenv"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

type ChatRequest struct {
	Prompt   string `json:"prompt"`
	Checkin  string `json:"checkin,omitempty"`
	Checkout string `json:"checkout,omitempty"`
}

type ChatResponse struct {
	Message     string                   `json:"message"`
	Hotels      []map[string]interface{} `json:"hotels,omitempty"`
	ParsedDates *service.DateRange       `json:"parsedDates,omitempty"`
}

type App struct {
	liteService  *service.LiteService
	genaiService *service.GenAIService
	logger       zerolog.Logger
	sessionDates map[string]*service.DateRange // sessionID -> date range
	dateMutex    sync.RWMutex
}

func getSessionID(r *http.Request) string {
	// Try to get session from cookie
	cookie, err := r.Cookie("session_id")
	if err == nil && cookie.Value != "" {
		return cookie.Value
	}
	// Fallback to IP + User-Agent as session identifier
	return fmt.Sprintf("%s-%s", r.RemoteAddr, r.Header.Get("User-Agent"))
}

func main() {
	// Configure zerolog
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	// Pretty logging for console
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})

	// Create a new logger instance to use throughout the application
	logger := log.Logger

	// Load .env from current directory
	if err := godotenv.Load(".env"); err != nil {
		logger.Fatal().Err(err).Msg("Error loading .env file")
	}

	// Check for required environment variables
	liteAPIKey := os.Getenv("LITE_API_KEY")
	if liteAPIKey == "" {
		liteAPIKey = os.Getenv("LITEAPI_KEY")
	}
	geminiAPIKey := os.Getenv("GEMINI_API_KEY")

	if liteAPIKey == "" || geminiAPIKey == "" {
		logger.Fatal().
			Bool("LITE_API_KEY_set", liteAPIKey != "").
			Bool("GEMINI_API_KEY_set", geminiAPIKey != "").
			Msg("Required environment variables not set")
	}

	ctx := context.Background()
	liteService := service.NewLiteService(liteAPIKey, logger.With().Str("component", "LiteService").Logger())
	scraperService := service.NewScraperService(logger.With().Str("component", "ScraperService").Logger())

	genaiService, err := service.NewGenAIService(ctx, geminiAPIKey, liteService, scraperService, logger.With().Str("component", "GenAIService").Logger())
	if err != nil {
		logger.Fatal().Err(err).Msg("Failed to initialize Gemini service")
	}
	defer genaiService.Close()

	app := &App{
		liteService:  liteService,
		genaiService: genaiService,
		logger:       logger,
		sessionDates: make(map[string]*service.DateRange),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", app.handleChat)
	mux.HandleFunc("/config", handleConfig)
	mux.HandleFunc("/regenerate-session", app.handleRegenerateSession)
	// mux.HandleFunc("/console-logs", handleConsoleLogs) // Console logs endpoint might need update or removal if using stdout

	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}

	logger.Info().Str("port", port).Msg("Server listening")
	logger.Fatal().Err(http.ListenAndServe(":"+port, corsMiddleware(mux))).Msg("Server stopped")
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Key")

		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func handleConfig(w http.ResponseWriter, r *http.Request) {
	apiUrl := os.Getenv("API_URL")
	if apiUrl == "" {
		host := r.Host
		if host == "" {
			host = "localhost:3000"
		}
		apiUrl = fmt.Sprintf("http://%s", host)
	}
	json.NewEncoder(w).Encode(map[string]string{
		"apiUrl": apiUrl,
	})
}

func (app *App) handleRegenerateSession(w http.ResponseWriter, r *http.Request) {
	app.logger.Info().Msg("Session regeneration requested")
	// Clear session date when regenerating
	sessionID := getSessionID(r)
	app.dateMutex.Lock()
	delete(app.sessionDates, sessionID)
	app.dateMutex.Unlock()
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("Session regenerated successfully"))
}

// Console logs handler removed as we are logging to stdout
// func handleConsoleLogs(w http.ResponseWriter, r *http.Request) {
// 	logMutex.Lock()
// 	defer logMutex.Unlock()
// 	json.NewEncoder(w).Encode(logBuffer)
// }

func (app *App) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req ChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	sessionID := getSessionID(r)

	// Update session dates if provided
	if req.Checkin != "" || req.Checkout != "" {
		app.dateMutex.Lock()
		if app.sessionDates[sessionID] == nil {
			app.sessionDates[sessionID] = &service.DateRange{}
		}
		if req.Checkin != "" {
			app.sessionDates[sessionID].Checkin = req.Checkin
		}
		if req.Checkout != "" {
			app.sessionDates[sessionID].Checkout = req.Checkout
		}
		currentDates := app.sessionDates[sessionID]
		app.dateMutex.Unlock()
		app.logger.Info().
			Str("session", sessionID).
			Str("checkin", currentDates.Checkin).
			Str("checkout", currentDates.Checkout).
			Msg("Dates updated for session")
	}

	// Get current dates for this session
	app.dateMutex.RLock()
	currentDates := app.sessionDates[sessionID]
	var checkin, checkout string
	if currentDates != nil {
		checkin = currentDates.Checkin
		checkout = currentDates.Checkout
	}
	app.dateMutex.RUnlock()

	app.logger.Info().
		Str("prompt", req.Prompt).
		Str("session", sessionID).
		Str("checkin", checkin).
		Str("checkout", checkout).
		Msg("User prompt received")

	// Generate Response using Gemini (which handles tool calls internally)
	responseMsg, hotels, parsedDates, err := app.genaiService.GenerateResponse(r.Context(), req.Prompt, checkin, checkout)
	if err != nil {
		app.logger.Error().Err(err).Msg("Error processing request")
		sendJSONResponse(w, ChatResponse{Message: "Sorry, I encountered an error processing your request."})
		return
	}

	// If dates were parsed, update the session
	if parsedDates != nil && (parsedDates.Checkin != "" || parsedDates.Checkout != "") {
		app.dateMutex.Lock()
		if app.sessionDates[sessionID] == nil {
			app.sessionDates[sessionID] = &service.DateRange{}
		}
		if parsedDates.Checkin != "" {
			app.sessionDates[sessionID].Checkin = parsedDates.Checkin
		}
		if parsedDates.Checkout != "" {
			app.sessionDates[sessionID].Checkout = parsedDates.Checkout
		}
		app.dateMutex.Unlock()
	}

	sendJSONResponse(w, ChatResponse{
		Message:     responseMsg,
		Hotels:      hotels,
		ParsedDates: parsedDates,
	})
}

func sendJSONResponse(w http.ResponseWriter, resp ChatResponse) {
	json.NewEncoder(w).Encode(resp)
}
