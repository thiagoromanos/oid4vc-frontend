package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// In-memory cache for presentation records (as in JS demo)
var presentationCache sync.Map

// --- SSE & WEBHOOK REALTIME EVENT BROKER ---

// SSEEvent represents a real-time event sent to frontend via Server-Sent Events.
type SSEEvent struct {
	Topic          string      `json:"topic"`
	ID             string      `json:"id,omitempty"`
	ExchangeID     string      `json:"exchange_id,omitempty"`
	PresentationID string      `json:"presentation_id,omitempty"`
	PresDefID      string      `json:"pres_def_id,omitempty"`
	DCQLQueryID    string      `json:"dcql_query_id,omitempty"`
	State          string      `json:"state,omitempty"`
	Status         string      `json:"status,omitempty"`
	Verified       *bool       `json:"verified,omitempty"`
	VerifiedClaims interface{} `json:"verified_claims,omitempty"`
	Errors         interface{} `json:"errors,omitempty"`
	Data           interface{} `json:"data,omitempty"`
}

type sseSubscriber struct {
	id    string
	topic string
}

// EventBroker manages SSE client subscriptions.
type EventBroker struct {
	sync.RWMutex
	subscribers map[chan SSEEvent]sseSubscriber
}

var eventBroker = &EventBroker{
	subscribers: make(map[chan SSEEvent]sseSubscriber),
}

func (b *EventBroker) Subscribe(ch chan SSEEvent, id, topic string) {
	b.Lock()
	defer b.Unlock()
	b.subscribers[ch] = sseSubscriber{id: id, topic: topic}
}

func (b *EventBroker) Unsubscribe(ch chan SSEEvent) {
	b.Lock()
	defer b.Unlock()
	delete(b.subscribers, ch)
	close(ch)
}

func (b *EventBroker) Publish(event SSEEvent) {
	b.RLock()
	defer b.RUnlock()
	for ch, sub := range b.subscribers {
		if sub.topic != "" && sub.topic != event.Topic {
			continue
		}
		if sub.id != "" &&
			sub.id != event.ID &&
			sub.id != event.ExchangeID &&
			sub.id != event.PresentationID &&
			sub.id != event.PresDefID &&
			sub.id != event.DCQLQueryID {
			continue
		}
		select {
		case ch <- event:
		default:
			log.Printf("[eventBroker] Channel full, dropping event for subscriber")
		}
	}
}

// handleWebhook handles webhooks dispatched from ACA-Py for issuance and presentation.
func handleWebhook(c *gin.Context) {
	topicParam := c.Param("topic")
	fullPath := c.Request.URL.Path
	walletID := c.GetHeader("x-wallet-id")

	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		log.Printf("[webhook] Failed to parse JSON body from %s: %v", fullPath, err)
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json"})
		return
	}

	log.Printf("[webhook] Incoming webhook: path=%s topic=%s wallet_id=%s body=%+v", fullPath, topicParam, walletID, body)

	isOID4VCI := strings.Contains(fullPath, "oid4vci") || strings.Contains(topicParam, "oid4vci") || body["exchange_id"] != nil
	isOID4VP := strings.Contains(fullPath, "oid4vp") || strings.Contains(topicParam, "oid4vp") || body["presentation_id"] != nil || body["pres_def_id"] != nil || body["dcql_query_id"] != nil

	if isOID4VCI {
		handleOID4VCIWebhook(c.Request.Context(), body)
	}
	if isOID4VP {
		handleOID4VPWebhook(c.Request.Context(), body)
	}

	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func handleOID4VCIWebhook(ctx context.Context, body map[string]interface{}) {
	exchangeID, _ := body["exchange_id"].(string)
	if exchangeID == "" {
		log.Printf("[webhook][oid4vci] No exchange_id in webhook body")
		return
	}
	state, _ := body["state"].(string)
	if state == "" {
		state, _ = body["status"].(string)
	}

	log.Printf("[webhook][oid4vci] Exchange %s state updated to: %s", exchangeID, state)

	if db != nil {
		coll := db.Collection("exchange_records")
		now := time.Now()
		update := bson.M{
			"$set": bson.M{
				"state":      state,
				"status":     state,
				"raw_record": body,
				"updatedAt":  now,
			},
		}
		opts := options.FindOneAndUpdate().SetUpsert(false).SetReturnDocument(options.After)
		var updated ExchangeRecord
		err := coll.FindOneAndUpdate(ctx, bson.M{"exchange_id": exchangeID}, update, opts).Decode(&updated)
		if err != nil {
			log.Printf("[webhook][oid4vci] Notice: exchange %s not found in mongo or error: %v", exchangeID, err)
		}
	}

	eventBroker.Publish(SSEEvent{
		Topic:      "oid4vci",
		ID:         exchangeID,
		ExchangeID: exchangeID,
		State:      state,
		Status:     state,
		Data:       body,
	})
}

func handleOID4VPWebhook(ctx context.Context, body map[string]interface{}) {
	presentationID, _ := body["presentation_id"].(string)
	presDefID, _ := body["pres_def_id"].(string)
	dcqlQueryID, _ := body["dcql_query_id"].(string)

	if presentationID == "" && presDefID != "" {
		if val, ok := presentationCache.Load(presDefID); ok {
			if m, ok := val.(map[string]interface{}); ok {
				presentationID, _ = m["presentation_id"].(string)
			}
		}
	}
	if presentationID == "" && dcqlQueryID != "" {
		if val, ok := presentationCache.Load(dcqlQueryID); ok {
			if m, ok := val.(map[string]interface{}); ok {
				presentationID, _ = m["presentation_id"].(string)
			}
		}
	}

	if presentationID == "" && db != nil {
		coll := db.Collection("presentation_records")
		var existing PresentationRecord
		var filter bson.M
		if presDefID != "" {
			filter = bson.M{"pres_def_id": presDefID}
		} else if dcqlQueryID != "" {
			filter = bson.M{"dcql_query_id": dcqlQueryID}
		}
		if filter != nil && coll.FindOne(ctx, filter).Decode(&existing) == nil {
			presentationID = existing.PresentationID
		}
	}

	state, _ := body["state"].(string)
	if state == "" {
		state, _ = body["status"].(string)
	}
	var verified *bool
	if v, ok := body["verified"].(bool); ok {
		verified = &v
	}
	claims := body["matched_credentials"]
	if claims == nil {
		claims = body["verified_claims"]
	}

	log.Printf("[webhook][oid4vp] Presentation %s (presDef=%s, dcql=%s) state: %s, verified: %v",
		presentationID, presDefID, dcqlQueryID, state, verified)

	now := time.Now()
	setFields := bson.M{
		"status":     state,
		"raw_record": body,
		"updatedAt":  now,
	}
	if verified != nil {
		setFields["verified"] = *verified
	}
	if claims != nil {
		setFields["verified_claims"] = claims
	}
	if errs, ok := body["errors"]; ok && errs != nil {
		setFields["errors"] = errs
	}

	filter := bson.M{}
	if presentationID != "" {
		filter["presentation_id"] = presentationID
	} else if presDefID != "" {
		filter["pres_def_id"] = presDefID
	} else if dcqlQueryID != "" {
		filter["dcql_query_id"] = dcqlQueryID
	}

	if len(filter) > 0 && db != nil {
		coll := db.Collection("presentation_records")
		opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
		var updated PresentationRecord
		if err := coll.FindOneAndUpdate(ctx, filter, bson.M{"$set": setFields}, opts).Decode(&updated); err == nil {
			if presentationID == "" && updated.PresentationID != "" {
				presentationID = updated.PresentationID
			}
			if presDefID == "" && updated.PresDefID != "" {
				presDefID = updated.PresDefID
			}
			if dcqlQueryID == "" && updated.DCQLQueryID != "" {
				dcqlQueryID = updated.DCQLQueryID
			}
		}
	}

	eventBroker.Publish(SSEEvent{
		Topic:          "oid4vp",
		ID:             presentationID,
		PresentationID: presentationID,
		PresDefID:      presDefID,
		DCQLQueryID:    dcqlQueryID,
		State:          state,
		Status:         state,
		Verified:       verified,
		VerifiedClaims: claims,
		Errors:         body["errors"],
		Data:           body,
	})
}

// handleSSEEvents streams real-time issuance and presentation events to clients.
func handleSSEEvents(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("Transfer-Encoding", "chunked")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	presID := c.Query("presentation_id")
	exchangeID := c.Query("exchange_id")
	id := c.Query("id")
	topic := c.Query("topic")
	presDefID := c.Query("pres_def_id")

	targetID := id
	if targetID == "" {
		if presID != "" {
			targetID = presID
		} else if exchangeID != "" {
			targetID = exchangeID
		} else if presDefID != "" {
			targetID = presDefID
		}
	}

	sendEvent := func(evt SSEEvent) {
		bytesData, err := json.Marshal(evt)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", string(bytesData))
		c.Writer.Flush()
	}

	// Immediately stream current state if found in Mongo
	if db != nil {
		if presID != "" || presDefID != "" || (targetID != "" && topic != "oid4vci") {
			lookupPresID := presID
			if lookupPresID == "" {
				lookupPresID = targetID
			}
			filter := bson.M{"presentation_id": lookupPresID}
			if presID == "" && presDefID != "" {
				filter = bson.M{"pres_def_id": presDefID}
			}
			var prec PresentationRecord
			if err := db.Collection("presentation_records").FindOne(c.Request.Context(), filter).Decode(&prec); err == nil {
				sendEvent(SSEEvent{
					Topic:          "oid4vp",
					ID:             prec.PresentationID,
					PresentationID: prec.PresentationID,
					PresDefID:      prec.PresDefID,
					DCQLQueryID:    prec.DCQLQueryID,
					State:          prec.Status,
					Status:         prec.Status,
					Verified:       prec.Verified,
					VerifiedClaims: prec.VerifiedClaims,
					Errors:         prec.Errors,
					Data:           prec.RawRecord,
				})
			}
		}
		if exchangeID != "" || (targetID != "" && topic == "oid4vci") {
			lookupExID := exchangeID
			if lookupExID == "" {
				lookupExID = targetID
			}
			var erec ExchangeRecord
			if err := db.Collection("exchange_records").FindOne(c.Request.Context(), bson.M{"exchange_id": lookupExID}).Decode(&erec); err == nil {
				sendEvent(SSEEvent{
					Topic:      "oid4vci",
					ID:         erec.ExchangeID,
					ExchangeID: erec.ExchangeID,
					State:      erec.State,
					Status:     erec.Status,
					Data:       erec.RawRecord,
				})
			}
		}
	}

	clientChan := make(chan SSEEvent, 32)
	eventBroker.Subscribe(clientChan, targetID, topic)
	defer eventBroker.Unsubscribe(clientChan)

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case evt, ok := <-clientChan:
			if !ok {
				return
			}
			sendEvent(evt)
		case <-ticker.C:
			if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	}
}

// --- CONFIG ENDPOINTS ---

func handleGetConfig(c *gin.Context) {
	config, err := getActiveConfig(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, config)
}

// parseCustomHeaders extracts [{name,value}, ...] from a request body field.
// Empty names are skipped; returns an empty slice (never nil) when the key is present.
func parseCustomHeaders(raw interface{}) ([]HeaderKV, bool) {
	arr, ok := raw.([]interface{})
	if !ok {
		return nil, false
	}
	out := make([]HeaderKV, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		value, _ := m["value"].(string)
		out = append(out, HeaderKV{Name: name, Value: value})
	}
	return out, true
}

func handlePostConfig(c *gin.Context) {
	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	config, err := getActiveConfig(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if val, ok := body["acapyUrl"].(string); ok {
		config.AcapyURL = val
	}
	if val, ok := body["bearerToken"].(string); ok {
		config.BearerToken = val
	}
	if headers, ok := parseCustomHeaders(body["customHeaders"]); ok {
		config.CustomHeaders = headers
		config.AdminAPIKey = "" // clear legacy field so sources do not fight
	}
	if val, ok := body["webhookUrl"].(string); ok {
		config.WebhookURL = val
	}
	if val, ok := body["authServerUrl"].(string); ok {
		config.AuthServerURL = val
	}
	if val, ok := body["authServerAdminToken"].(string); ok {
		config.AuthServerAdminToken = val
	}
	if val, ok := body["authServerPublicUrl"].(string); ok {
		config.AuthServerPublicURL = val
	}
	if val, ok := body["authServerPrivateUrl"].(string); ok {
		config.AuthServerPrivateURL = val
	}
	if val, ok := body["tenantSecret"].(string); ok {
		config.TenantSecret = val
	}

	config.UpdatedAt = time.Now()
	coll := db.Collection("configs")
	_, err = coll.UpdateOne(c.Request.Context(), bson.M{"_id": config.ID}, bson.M{"$set": config})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, config)
}

// --- MULTITENANCY ENDPOINTS ---

const defaultMdocCertPEM = "-----BEGIN CERTIFICATE-----\n" +
	"MIIB1DCCAXmgAwIBAgIIdNRHwTfOGwcwCgYIKoZIzj0EAwIwDTELMAkGA1UEBhMC\n" +
	"Q0EwHhcNMjYwNDEzMTkyNDAwWhcNMzYwNDEzMTkyNDAwWjANMQswCQYDVQQGEwJD\n" +
	"QTBZMBMGByqGSM49AgEGCCqGSM49AwEHA0IABNKdpd24SPAyNLWNd4J/hlEU5awn\n" +
	"h26s4sQnJ6cy5tzF92eoNCoz/RKeUD2pCUStdJhN3qYnXgnMbDqLlGIt0bmjgcIw\n" +
	"gb8wEgYDVR0TAQH/BAgwBgEB/wIBADAdBgNVHQ4EFgQUQHLNvJUIYoRcUOiu5qhb\n" +
	"vaxt4UgwDgYDVR0PAQH/BAQDAgEGMCIGA1UdEgQbMBmGF21haWx0bzp1c2VyQGV4\n" +
	"YW1wbGUuY29tMCMGA1UdHwQcMBowGKAWoBSGEmh0dHA6Ly9leGFtcGxlLmNvbTAR\n" +
	"BglghkgBhvhCAQEEBAMCAAcwHgYJYIZIAYb4QgENBBEWD3hjYSBjZXJ0aWZpY2F0\n" +
	"ZTAKBggqhkjOPQQDAgNJADBGAiEA0zfq5zFY1hz9E//K9n/JlcVDZ+WN1bTduq8u\n" +
	"/MXtoPkCIQCQw3KbsNB9e/2yskidmuJe5CdFK3VvZpw0SC8IsG2H5A==\n" +
	"-----END CERTIFICATE-----\n"

const defaultMdocPrivateKeyPEM = "-----BEGIN PRIVATE KEY-----\n" +
	"MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQg6Al13xaXxheg2tsc\n" +
	"IQEdUKWRqaCAdcHCfPxw6+yTufWhRANCAATSnaXduEjwMjS1jXeCf4ZRFOWsJ4du\n" +
	"rOLEJyenMubcxfdnqDQqM/0SnlA9qQlErXSYTd6mJ14JzGw6i5RiLdG5\n" +
	"-----END PRIVATE KEY-----\n"

func handleCreateTenant(c *gin.Context) {
	var logs []string
	logEntry := func(msg string, data interface{}) {
		entry := msg
		if data != nil {
			bytesData, _ := json.Marshal(data)
			entry = fmt.Sprintf("%s: %s", msg, string(bytesData))
		}
		logs = append(logs, entry)
		log.Printf("[create-tenant] %s", entry)
	}

	var reqBody map[string]interface{}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "logs": logs})
		return
	}

	config, err := getActiveConfig(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "logs": logs})
		return
	}

	targetURL := config.AcapyURL
	if val, ok := reqBody["acapyUrl"].(string); ok && val != "" {
		targetURL = val
	}

	targetHeaders := config.CustomHeaders
	if headers, ok := parseCustomHeaders(reqBody["customHeaders"]); ok {
		targetHeaders = headers
	}
	// Legacy fallback for older configs that still only have adminApiKey
	targetAdminKey := ""
	if len(targetHeaders) == 0 {
		targetAdminKey = config.AdminAPIKey
	}

	resolvedAuthServerURL := config.AuthServerURL
	if val, ok := reqBody["authServerUrl"].(string); ok && val != "" {
		resolvedAuthServerURL = val
	}
	resolvedAuthServerAdminToken := config.AuthServerAdminToken
	if val, ok := reqBody["authServerAdminToken"].(string); ok && val != "" {
		resolvedAuthServerAdminToken = val
	}
	resolvedAuthServerPublicURL := config.AuthServerPublicURL
	if val, ok := reqBody["authServerPublicUrl"].(string); ok && val != "" {
		resolvedAuthServerPublicURL = val
	}
	resolvedAuthServerPrivateURL := config.AuthServerPrivateURL
	if val, ok := reqBody["authServerPrivateUrl"].(string); ok && val != "" {
		resolvedAuthServerPrivateURL = val
	}
	resolvedTenantSecret := config.TenantSecret
	if val, ok := reqBody["tenantSecret"].(string); ok && val != "" {
		resolvedTenantSecret = val
	}

	customCfg := &Config{
		AcapyURL:      targetURL,
		AdminAPIKey:   targetAdminKey,
		CustomHeaders: targetHeaders,
	}
	acapyClient, _, err := getAcapyClient(c.Request.Context(), customCfg)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "logs": logs})
		return
	}

	nowTs := time.Now().UnixMilli()
	walletName := fmt.Sprintf("tenant_%d", nowTs)
	if val, ok := reqBody["wallet_name"].(string); ok && val != "" {
		walletName = val
	}
	walletKey := fmt.Sprintf("key_%d", nowTs)
	if val, ok := reqBody["wallet_key"].(string); ok && val != "" {
		walletKey = val
	}
	label := "OID4VCI Tenant"
	if val, ok := reqBody["label"].(string); ok && val != "" {
		label = val
	} else {
		label = walletName
	}
	walletType := "askar"
	if val, ok := reqBody["wallet_type"].(string); ok && val != "" {
		walletType = val
	}
	resolvedWebhookURL := ""
	if val, ok := reqBody["wallet_webhook"].(string); ok && strings.TrimSpace(val) != "" {
		resolvedWebhookURL = strings.TrimSpace(val)
	} else if config.WebhookURL != "" {
		resolvedWebhookURL = config.WebhookURL
	} else if env := os.Getenv("WEBHOOK_URL"); env != "" {
		resolvedWebhookURL = env
	} else {
		resolvedWebhookURL = "http://localhost:5000/api/webhook"
	}

	walletWebhook := []string{}
	if resolvedWebhookURL != "" {
		walletWebhook = append(walletWebhook, resolvedWebhookURL)
	}
	if rawList, ok := reqBody["wallet_webhook_urls"].([]interface{}); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok && s != "" && s != resolvedWebhookURL {
				walletWebhook = append(walletWebhook, s)
			}
		}
	}

	// ── STEP 1: Create Wallet / Tenant ──
	logEntry(fmt.Sprintf("Step 1: Creating ACA-Py subwallet via POST /multitenancy/wallet (webhook: %s)", resolvedWebhookURL), nil)
	walletReqBody := map[string]interface{}{
		"wallet_name":         walletName,
		"wallet_key":          walletKey,
		"label":               label,
		"wallet_type":         walletType,
		"key_management_mode": "managed",
		"wallet_webhook_urls": walletWebhook,
	}

	resBytes, statusCode, err := acapyClient.DoRequest(c.Request.Context(), "POST", "/multitenancy/wallet", walletReqBody, nil)
	if err != nil || statusCode >= 400 {
		errMsg := formatErrorMsg(err, resBytes)
		log.Printf("[create-tenant] Fatal error step 1: %s", errMsg)
		c.JSON(statusCode, gin.H{"error": errMsg, "logs": logs})
		return
	}

	var walletData map[string]interface{}
	_ = json.Unmarshal(resBytes, &walletData)
	walletID, _ := walletData["wallet_id"].(string)
	retWalletName, _ := walletData["wallet_name"].(string)
	if retWalletName == "" {
		retWalletName = walletName
	}
	logEntry("Step 1 OK — wallet created", map[string]interface{}{"wallet_id": walletID, "wallet_name": retWalletName})

	// ── STEP 2: Get Bearer Token ──
	logEntry(fmt.Sprintf("Step 2: Fetching token via POST /multitenancy/wallet/%s/token", walletID), nil)
	tokenReqBody := map[string]interface{}{}
	if walletKey != "" {
		tokenReqBody["wallet_key"] = walletKey
	}

	tokenBytes, statusCode, err := acapyClient.DoRequest(c.Request.Context(), "POST", fmt.Sprintf("/multitenancy/wallet/%s/token", walletID), tokenReqBody, nil)
	if err != nil || statusCode >= 400 {
		errMsg := formatErrorMsg(err, tokenBytes)
		log.Printf("[create-tenant] Fatal error step 2: %s", errMsg)
		c.JSON(statusCode, gin.H{"error": errMsg, "logs": logs})
		return
	}

	var tokenData map[string]interface{}
	_ = json.Unmarshal(tokenBytes, &tokenData)
	token, _ := tokenData["token"].(string)
	logEntry("Step 2 OK — token obtained", nil)

	tenantClient := &AcapyClient{
		BaseURL:       strings.TrimRight(targetURL, "/"),
		BearerToken:   token,
		AdminAPIKey:   targetAdminKey,
		CustomHeaders: targetHeaders,
		HTTPClient:    &http.Client{Timeout: 15 * time.Second},
	}

	// ── STEPS 3-5: Auth-server setup (optional) ──
	authStepResults := make(map[string]interface{})
	if resolvedAuthServerURL != "" {
		authClient := &http.Client{Timeout: 15 * time.Second}
		authBaseURL := strings.TrimRight(resolvedAuthServerURL, "/")

		doAuthRequest := func(method, path string, body interface{}) ([]byte, int, error) {
			var bodyReader io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				bodyReader = bytes.NewReader(b)
			}
			req, err := http.NewRequestWithContext(c.Request.Context(), method, authBaseURL+path, bodyReader)
			if err != nil {
				return nil, 0, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Authorization", "Bearer "+resolvedAuthServerAdminToken)
			resp, err := authClient.Do(req)
			if err != nil {
				return nil, 0, err
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			return b, resp.StatusCode, err
		}

		// Step 3: Create auth-server tenant
		logEntry(fmt.Sprintf("Step 3: Creating auth-server tenant for wallet_id=%s via POST %s/admin/tenants", walletID, resolvedAuthServerURL), nil)
		tenantPayload := map[string]interface{}{
			"uid":    walletID,
			"name":   retWalletName,
			"active": true,
			"notes":  "oid4vc-frontend provisioned tenant",
		}
		b3, code3, err3 := doAuthRequest("POST", "/admin/tenants", tenantPayload)
		if err3 != nil || code3 >= 400 {
			errMsg := formatErrorMsg(err3, b3)
			logEntry("Step 3 WARN — auth-server tenant creation failed (continuing)", errMsg)
			authStepResults["tenantError"] = errMsg
		} else {
			var tRes map[string]interface{}
			_ = json.Unmarshal(b3, &tRes)
			authStepResults["tenant"] = tRes
			logEntry("Step 3 OK — auth-server tenant created", tRes)
		}

		// Step 4: Create ES256 signing key
		notBefore := time.Now()
		notAfter := notBefore.AddDate(1, 0, 0)
		logEntry(fmt.Sprintf("Step 4: Creating ES256 signing key for tenant via POST %s/admin/tenants/%s/keys", resolvedAuthServerURL, walletID), nil)
		logEntry(fmt.Sprintf("  Key validity: %s → %s", notBefore.Format(time.RFC3339), notAfter.Format(time.RFC3339)), nil)
		keyPayload := map[string]interface{}{
			"alg":        "ES256",
			"not_before": notBefore.Format(time.RFC3339),
			"not_after":  notAfter.Format(time.RFC3339),
			"status":     "active",
		}
		b4, code4, err4 := doAuthRequest("POST", fmt.Sprintf("/admin/tenants/%s/keys", walletID), keyPayload)
		if err4 != nil || code4 >= 400 {
			errMsg := formatErrorMsg(err4, b4)
			logEntry("Step 4 WARN — signing key creation failed (continuing)", errMsg)
			authStepResults["keyError"] = errMsg
		} else {
			var kRes map[string]interface{}
			_ = json.Unmarshal(b4, &kRes)
			authStepResults["key"] = kRes
			logEntry("Step 4 OK — signing key created", kRes)
		}

		// Step 5: Create OAuth client
		logEntry(fmt.Sprintf("Step 5: Creating OAuth client for tenant via POST %s/admin/tenants/%s/clients", resolvedAuthServerURL, walletID), nil)
		clientPayload := map[string]interface{}{
			"client_id":          "client1",
			"client_auth_method": "client_secret_basic",
			"client_secret":      resolvedTenantSecret,
		}
		b5, code5, err5 := doAuthRequest("POST", fmt.Sprintf("/admin/tenants/%s/clients", walletID), clientPayload)
		if err5 != nil || code5 >= 400 {
			errMsg := formatErrorMsg(err5, b5)
			logEntry("Step 5 WARN — OAuth client creation failed (continuing)", errMsg)
			authStepResults["clientError"] = errMsg
		} else {
			var cRes map[string]interface{}
			_ = json.Unmarshal(b5, &cRes)
			authStepResults["client"] = cRes
			logEntry("Step 5 OK — OAuth client created", cRes)
		}

		// Step 6: Configure ACA-Py issuer metadata
		if resolvedAuthServerPublicURL != "" && resolvedAuthServerPrivateURL != "" {
			logEntry("Step 6: Configuring ACA-Py issuer metadata via PUT /oid4vci/issuer/configuration", nil)
			issuerPayload := map[string]interface{}{
				"authorization_servers": []map[string]interface{}{
					{
						"public_url":  fmt.Sprintf("%s/tenants/%s", strings.TrimRight(resolvedAuthServerPublicURL, "/"), walletID),
						"private_url": fmt.Sprintf("%s/tenants/%s", strings.TrimRight(resolvedAuthServerPrivateURL, "/"), walletID),
						"auth_type":   "client_secret_basic",
						"client_credentials": map[string]interface{}{
							"client_id":     "client1",
							"client_secret": resolvedTenantSecret,
						},
					},
				},
			}
			logEntry("Step 6: Issuer configuration payload", issuerPayload)

			b6, code6, err6 := tenantClient.DoRequest(c.Request.Context(), "PUT", "/oid4vci/issuer/configuration", issuerPayload, nil)
			if err6 != nil || code6 >= 400 {
				errMsg := formatErrorMsg(err6, b6)
				logEntry("Step 6 WARN — issuer configuration failed (continuing)", errMsg)
				authStepResults["issuerConfigError"] = errMsg
			} else {
				var iRes map[string]interface{}
				_ = json.Unmarshal(b6, &iRes)
				authStepResults["issuerConfig"] = iRes
				logEntry("Step 6 OK — issuer configuration set", iRes)
			}

			// Step 7: Create Signing DID
			logEntry("Step 7: Creating signing DID for tenant via POST /did/jwk/create", nil)
			didPayload := map[string]interface{}{
				"key_type": "p256",
			}
			didBytes, didCode, didErr := tenantClient.DoRequest(c.Request.Context(), "POST", "/did/jwk/create", didPayload, nil)
			if didErr != nil || didCode >= 400 {
				errMsg := formatErrorMsg(didErr, didBytes)
				logEntry("Step 7 WARN — signing DID creation failed (continuing)", errMsg)
				authStepResults["didError"] = errMsg
			} else {
				var didRes map[string]interface{}
				_ = json.Unmarshal(didBytes, &didRes)
				authStepResults["signingDid"] = didRes
				if did, ok := didRes["did"].(string); ok {
					logEntry("Step 7 OK — signing DID created", map[string]interface{}{"did": did})
					// Persist the signing DID to did_records so it is available for credential issuance
					didRec := DidRecord{
						DID:       did,
						Method:    "jwk",
						KeyType:   "p256",
						Verkey:    "",
						Posture:   "wallet_only",
						Metadata:  map[string]interface{}{},
						RawRecord: didRes,
						CreatedAt: time.Now(),
					}
					didColl := db.Collection("did_records")
					didOpts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
					var savedDidRecord DidRecord
					_ = didColl.FindOneAndUpdate(c.Request.Context(), bson.M{"did": did}, bson.M{"$set": didRec}, didOpts).Decode(&savedDidRecord)
					authStepResults["signingDidRecord"] = savedDidRecord
					logEntry("Step 7 OK — signing DID persisted to did_records", map[string]interface{}{"did": did})
				}
			}
		} else {
			logEntry("Step 6 SKIPPED — authServerPublicUrl or authServerPrivateUrl not provided", nil)
		}
	} else {
		logEntry("Steps 3-6 SKIPPED — no authServerUrl provided", nil)
	}

	// ── STEP 8: Import mDOC Signing Key ──
	mdocCert := defaultMdocCertPEM
	if val, ok := reqBody["mdoc_certificate_pem"].(string); ok && val != "" {
		mdocCert = val
	}
	mdocPrivKey := defaultMdocPrivateKeyPEM
	if val, ok := reqBody["mdoc_private_key_pem"].(string); ok && val != "" {
		mdocPrivKey = val
	}

	logEntry("Step 8: Importing mDOC signing key via POST /mso-mdoc/signing-keys/import", nil)
	mdocKeyPayload := map[string]interface{}{
		"certificate_pem": mdocCert,
		"private_key_pem": mdocPrivKey,
		"doctype":         "org.iso.18013.5.1.mDL",
		"label":           "mDOC signing key",
	}
	b8, code8, err8 := tenantClient.DoRequest(c.Request.Context(), "POST", "/mso-mdoc/signing-keys/import", mdocKeyPayload, nil)
	if err8 != nil || code8 >= 400 {
		errMsg := formatErrorMsg(err8, b8)
		logEntry("Step 8 WARN — mDOC signing key import failed (continuing)", errMsg)
		authStepResults["mdocSigningKeyError"] = errMsg
	} else {
		var kRes map[string]interface{}
		_ = json.Unmarshal(b8, &kRes)
		authStepResults["mdocSigningKey"] = kRes
		if keyID, ok := kRes["id"].(string); ok {
			logEntry("Step 8 OK — mDOC signing key imported", map[string]interface{}{"id": keyID})
		} else {
			logEntry("Step 8 OK — mDOC signing key imported", kRes)
		}
	}

	// ── STEP 9: Register mDOC Trust Anchor ──
	logEntry("Step 9: Registering mDOC trust anchor via POST /mso-mdoc/trust-anchors", nil)
	mdocTrustPayload := map[string]interface{}{
		"certificate_pem": mdocCert,
	}
	b9, code9, err9 := tenantClient.DoRequest(c.Request.Context(), "POST", "/mso-mdoc/trust-anchors", mdocTrustPayload, nil)
	if err9 != nil || code9 >= 400 {
		errMsg := formatErrorMsg(err9, b9)
		logEntry("Step 9 WARN — mDOC trust anchor registration failed (continuing)", errMsg)
		authStepResults["mdocTrustAnchorError"] = errMsg
	} else {
		var tRes map[string]interface{}
		_ = json.Unmarshal(b9, &tRes)
		authStepResults["mdocTrustAnchor"] = tRes
		logEntry("Step 9 OK — mDOC trust anchor registered", tRes)
	}

	// Persist to MongoDB Config
	logEntry("Saving tenant + auth config to database", nil)
	config.AcapyURL = targetURL
	if targetHeaders != nil {
		config.CustomHeaders = targetHeaders
		config.AdminAPIKey = ""
	}
	config.BearerToken = token
	config.ActiveTenant = &ActiveTenant{
		WalletID:   walletID,
		WalletName: retWalletName,
		Label:      label,
		Token:      token,
		WebhookURL: resolvedWebhookURL,
		CreatedAt:  time.Now(),
	}
	if resolvedAuthServerURL != "" {
		config.AuthServerURL = resolvedAuthServerURL
	}
	if resolvedAuthServerAdminToken != "" {
		config.AuthServerAdminToken = resolvedAuthServerAdminToken
	}
	if resolvedAuthServerPublicURL != "" {
		config.AuthServerPublicURL = resolvedAuthServerPublicURL
	}
	if resolvedAuthServerPrivateURL != "" {
		config.AuthServerPrivateURL = resolvedAuthServerPrivateURL
	}
	if resolvedTenantSecret != "" {
		config.TenantSecret = resolvedTenantSecret
	}
	config.UpdatedAt = time.Now()

	coll := db.Collection("configs")
	_, _ = coll.UpdateOne(c.Request.Context(), bson.M{"_id": config.ID}, bson.M{"$set": config})
	logEntry("Configuration saved successfully", nil)

	c.JSON(http.StatusOK, gin.H{
		"success":         true,
		"wallet_id":       walletID,
		"wallet_name":     walletName,
		"token":           token,
		"authStepResults": authStepResults,
		"logs":            logs,
		"config":          config,
	})
}

// --- DID MANAGEMENT ENDPOINTS ---

func handleCreateDid(c *gin.Context) {

	var logs []string
	logEntry := func(msg string, data interface{}) {
		entry := msg
		if data != nil {
			bytesData, _ := json.Marshal(data)
			entry = fmt.Sprintf("%s: %s", msg, string(bytesData))
		}
		logs = append(logs, entry)
		log.Printf("[create-tenant] %s", entry)
	}

	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var reqBody map[string]interface{}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	method := "key"
	if val, ok := reqBody["method"].(string); ok && val != "" {
		method = val
	}
	keyType := "ed25519"
	if val, ok := reqBody["key_type"].(string); ok && val != "" {
		keyType = val
	}

	var payload map[string]interface{}
	var requestUri string

	if method == "jwk" {
		if keyType != "ed25519" && keyType != "p256" && err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		payload = map[string]interface{}{
			"key_type": "p256",
		}

		logEntry("Keytype com jwk: ", keyType)

		requestUri = "/did/jwk/create"
	} else {
		payload = map[string]interface{}{
			"method": method,
			"options": map[string]interface{}{
				"key_type": keyType,
			},
		}
		if seed, ok := reqBody["seed"].(string); ok && strings.TrimSpace(seed) != "" {
			payload["seed"] = strings.TrimSpace(seed)
		}
		requestUri = "/wallet/did/create"
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", requestUri, payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var respData map[string]interface{}
	_ = json.Unmarshal(resBytes, &respData)

	didInfo := respData

	var didStr string
	var verkeyStr string
	var postureStr string
	var metadataVal string

	if method == "jwk" {
		didStr, _ = didInfo["did"].(string)
	} else {
		if resultObj, ok := respData["result"].(map[string]interface{}); ok {
			didInfo = resultObj
		}

		didStr, _ := didInfo["did"].(string)
		if didStr == "" {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to extract DID from ACA-Py response", "raw": respData})
			return
		}

		verkeyStr, _ = didInfo["verkey"].(string)
		postureStr, _ := didInfo["posture"].(string)
		if postureStr == "" {
			postureStr = "wallet_only"
		}
		metadataVal := didInfo["metadata"]
		if metadataVal == nil {
			metadataVal = map[string]interface{}{}
		}
	}

	didRec := DidRecord{
		DID:       didStr,
		Method:    method,
		KeyType:   keyType,
		Verkey:    verkeyStr,
		Posture:   postureStr,
		Metadata:  metadataVal,
		RawRecord: didInfo,
		CreatedAt: time.Now(),
	}

	coll := db.Collection("did_records")
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var savedRecord DidRecord
	_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"did": didStr}, bson.M{"$set": didRec}, opts).Decode(&savedRecord)

	c.JSON(http.StatusOK, gin.H{
		"success":       true,
		"didRecord":     savedRecord,
		"acapyResponse": respData,
	})
}

func handleGetDidRecords(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err == nil {
		resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "GET", "/wallet/did", nil, nil)
		if err == nil && statusCode < 400 {
			var respData map[string]interface{}
			if json.Unmarshal(resBytes, &respData) == nil {
				if results, ok := respData["results"].([]interface{}); ok {
					coll := db.Collection("did_records")
					for _, item := range results {
						if dMap, ok := item.(map[string]interface{}); ok {
							didStr, _ := dMap["did"].(string)
							if didStr != "" {
								method, _ := dMap["method"].(string)
								if method == "" {
									method = "key"
								}
								keyType, _ := dMap["key_type"].(string)
								if keyType == "" {
									keyType = "ed25519"
								}
								verkey, _ := dMap["verkey"].(string)
								posture, _ := dMap["posture"].(string)
								if posture == "" {
									posture = "wallet_only"
								}
								metadata := dMap["metadata"]
								if metadata == nil {
									metadata = map[string]interface{}{}
								}
								opts := options.FindOneAndUpdate().SetUpsert(true)
								didRec := bson.M{
									"did":        didStr,
									"method":     method,
									"key_type":   keyType,
									"verkey":     verkey,
									"posture":    posture,
									"metadata":   metadata,
									"raw_record": dMap,
									"createdAt":  time.Now(),
								}
								_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"did": didStr}, bson.M{"$set": didRec}, opts)
							}
						}
					}
				}
			}
		}
	}

	coll := db.Collection("did_records")
	opts := options.Find().SetSort(bson.M{"createdAt": -1})
	cursor, err := coll.Find(c.Request.Context(), bson.M{}, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer cursor.Close(c.Request.Context())

	var records []DidRecord
	if err := cursor.All(c.Request.Context(), &records); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if records == nil {
		records = []DidRecord{}
	}

	c.JSON(http.StatusOK, records)
}

func handleSetPublicDid(c *gin.Context) {
	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	didStr, _ := body["did"].(string)
	if didStr == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "DID is required"})
		return
	}

	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", fmt.Sprintf("/wallet/did/public?did=%s", didStr), nil, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var respData map[string]interface{}
	_ = json.Unmarshal(resBytes, &respData)

	coll := db.Collection("did_records")
	opts := options.FindOneAndUpdate().SetReturnDocument(options.After)
	var updated DidRecord
	_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"did": didStr}, bson.M{"$set": bson.M{"posture": "public", "raw_record": respData}}, opts).Decode(&updated)

	c.JSON(http.StatusOK, gin.H{
		"success":       true,
		"didRecord":     updated,
		"acapyResponse": respData,
	})
}

// --- CREDENTIAL SUPPORTED ENDPOINTS ---

func handleCreateSdJwtSupported(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var payload map[string]interface{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vci/credential-supported/create/sd-jwt", payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var acapyRecord map[string]interface{}
	_ = json.Unmarshal(resBytes, &acapyRecord)

	supportedCredID, _ := acapyRecord["supported_cred_id"].(string)
	if supportedCredID == "" {
		supportedCredID, _ = acapyRecord["identifier"].(string)
	}
	if supportedCredID == "" {
		supportedCredID, _ = payload["id"].(string)
	}

	identifier, _ := acapyRecord["identifier"].(string)
	if identifier == "" {
		identifier, _ = payload["id"].(string)
	}
	vct, _ := acapyRecord["vct"].(string)
	if vct == "" {
		vct, _ = payload["vct"].(string)
	}
	format, _ := acapyRecord["format"].(string)
	if format == "" {
		format, _ = payload["format"].(string)
	}
	if format == "" {
		format = "vc+sd-jwt"
	}

	sdList := parseStringArray(payload["sd_list"])
	cryptoMethods := parseStringArray(payload["cryptographic_binding_methods_supported"])
	if len(cryptoMethods) == 0 {
		cryptoMethods = []string{"did"}
	}
	signingAlgs := parseStringArray(payload["credential_signing_alg_values_supported"])
	if len(signingAlgs) == 0 {
		signingAlgs = []string{"ES256K"}
	}

	metadata, _ := payload["credential_metadata"].(map[string]interface{})
	if metadata == nil {
		metadata, _ = acapyRecord["credential_metadata"].(map[string]interface{})
	}
	if metadata == nil {
		metadata = map[string]interface{}{}
	}

	rec := SupportedCredential{
		SupportedCredID:                      supportedCredID,
		Identifier:                           identifier,
		VCT:                                  vct,
		Format:                               format,
		SDList:                               sdList,
		CryptographicBindingMethodsSupported: cryptoMethods,
		CredentialSigningAlgValuesSupported:  signingAlgs,
		CredentialMetadata:                   metadata,
		RawRecord:                            acapyRecord,
		UpdatedAt:                            time.Now(),
		CreatedAt:                            time.Now(),
	}

	coll := db.Collection("supported_credentials")
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var savedRecord SupportedCredential
	_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"supported_cred_id": supportedCredID}, bson.M{"$set": rec}, opts).Decode(&savedRecord)

	c.JSON(http.StatusOK, gin.H{
		"success":           true,
		"supported_cred_id": supportedCredID,
		"record":            savedRecord,
		"acapyResponse":     acapyRecord,
	})
}

func handleCreateJwtSupported(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var payload map[string]interface{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if payload["format"] == nil || payload["format"] == "" {
		payload["format"] = "jwt_vc_json"
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vci/credential-supported/create/jwt", payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var acapyRecord map[string]interface{}
	_ = json.Unmarshal(resBytes, &acapyRecord)

	supportedCredID, _ := acapyRecord["supported_cred_id"].(string)
	if supportedCredID == "" {
		supportedCredID, _ = acapyRecord["identifier"].(string)
	}
	if supportedCredID == "" {
		supportedCredID, _ = payload["id"].(string)
	}

	identifier, _ := acapyRecord["identifier"].(string)
	if identifier == "" {
		identifier, _ = payload["id"].(string)
	}
	vct, _ := acapyRecord["vct"].(string)
	if vct == "" {
		if credDef, ok := payload["credential_definition"].(map[string]interface{}); ok {
			if typesArr, ok := credDef["type"].([]interface{}); ok && len(typesArr) > 0 {
				vct, _ = typesArr[len(typesArr)-1].(string)
			}
		}
	}
	format, _ := acapyRecord["format"].(string)
	if format == "" {
		format, _ = payload["format"].(string)
	}
	if format == "" {
		format = "jwt_vc_json"
	}

	sdList := parseStringArray(payload["sd_list"])
	cryptoMethods := parseStringArray(payload["cryptographic_binding_methods_supported"])
	if len(cryptoMethods) == 0 {
		cryptoMethods = []string{"did"}
	}
	signingAlgs := parseStringArray(payload["credential_signing_alg_values_supported"])
	if len(signingAlgs) == 0 {
		signingAlgs = []string{"ES256K"}
	}

	metadata, _ := payload["credential_metadata"].(map[string]interface{})
	if metadata == nil {
		metadata, _ = acapyRecord["credential_metadata"].(map[string]interface{})
	}
	if metadata == nil {
		metadata = map[string]interface{}{}
	}

	rec := SupportedCredential{
		SupportedCredID:                      supportedCredID,
		Identifier:                           identifier,
		VCT:                                  vct,
		Format:                               format,
		SDList:                               sdList,
		CryptographicBindingMethodsSupported: cryptoMethods,
		CredentialSigningAlgValuesSupported:  signingAlgs,
		CredentialMetadata:                   metadata,
		RawRecord:                            acapyRecord,
		UpdatedAt:                            time.Now(),
		CreatedAt:                            time.Now(),
	}

	coll := db.Collection("supported_credentials")
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var savedRecord SupportedCredential
	_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"supported_cred_id": supportedCredID}, bson.M{"$set": rec}, opts).Decode(&savedRecord)

	c.JSON(http.StatusOK, gin.H{
		"success":           true,
		"supported_cred_id": supportedCredID,
		"record":            savedRecord,
		"acapyResponse":     acapyRecord,
	})
}

func handleCreateMsoMdocSupported(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var payload map[string]interface{}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if payload["format"] == nil || payload["format"] == "" {
		payload["format"] = "mso_mdoc"
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vci/credential-supported/create/mso-mdoc", payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var acapyRecord map[string]interface{}
	_ = json.Unmarshal(resBytes, &acapyRecord)

	supportedCredID, _ := acapyRecord["supported_cred_id"].(string)
	if supportedCredID == "" {
		supportedCredID, _ = acapyRecord["identifier"].(string)
	}
	if supportedCredID == "" {
		supportedCredID, _ = payload["id"].(string)
	}

	identifier, _ := acapyRecord["identifier"].(string)
	if identifier == "" {
		identifier, _ = payload["id"].(string)
	}
	vct, _ := acapyRecord["vct"].(string)
	if vct == "" {
		vct, _ = payload["doctype"].(string)
	}
	format, _ := acapyRecord["format"].(string)
	if format == "" {
		format, _ = payload["format"].(string)
	}
	if format == "" {
		format = "mso_mdoc"
	}

	sdList := parseStringArray(payload["sd_list"])
	cryptoMethods := parseStringArray(payload["cryptographic_binding_methods_supported"])
	if len(cryptoMethods) == 0 {
		cryptoMethods = []string{"cose_key"}
	}
	signingAlgs := parseStringArray(payload["credential_signing_alg_values_supported"])
	if len(signingAlgs) == 0 {
		signingAlgs = []string{"-7"}
	}

	metadata, _ := payload["credential_metadata"].(map[string]interface{})
	if metadata == nil {
		metadata, _ = acapyRecord["credential_metadata"].(map[string]interface{})
	}
	if metadata == nil {
		metadata = map[string]interface{}{}
	}

	rec := SupportedCredential{
		SupportedCredID:                      supportedCredID,
		Identifier:                           identifier,
		VCT:                                  vct,
		Format:                               format,
		SDList:                               sdList,
		CryptographicBindingMethodsSupported: cryptoMethods,
		CredentialSigningAlgValuesSupported:  signingAlgs,
		CredentialMetadata:                   metadata,
		RawRecord:                            acapyRecord,
		UpdatedAt:                            time.Now(),
		CreatedAt:                            time.Now(),
	}

	coll := db.Collection("supported_credentials")
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var savedRecord SupportedCredential
	_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"supported_cred_id": supportedCredID}, bson.M{"$set": rec}, opts).Decode(&savedRecord)

	c.JSON(http.StatusOK, gin.H{
		"success":           true,
		"supported_cred_id": supportedCredID,
		"record":            savedRecord,
		"acapyResponse":     acapyRecord,
	})
}

func parseStringArray(val interface{}) []string {
	if val == nil {
		return []string{}
	}
	if arr, ok := val.([]interface{}); ok {
		res := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok {
				res = append(res, s)
			}
		}
		return res
	}
	if arr, ok := val.([]string); ok {
		return arr
	}
	return []string{}
}

func handleGetSupportedRecords(c *gin.Context) {
	coll := db.Collection("supported_credentials")
	opts := options.Find().SetSort(bson.M{"createdAt": -1})
	cursor, err := coll.Find(c.Request.Context(), bson.M{}, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer cursor.Close(c.Request.Context())

	var records []SupportedCredential
	if err := cursor.All(c.Request.Context(), &records); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if records == nil {
		records = []SupportedCredential{}
	}

	c.JSON(http.StatusOK, records)
}

func handleGetSupportedRecordByID(c *gin.Context) {
	supportedCredID := c.Param("supported_cred_id")
	client, _, err := getAcapyClient(c.Request.Context(), nil)

	var acapyRecord map[string]interface{}
	if err == nil {
		resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "GET", fmt.Sprintf("/oid4vci/credential-supported/records/%s", supportedCredID), nil, nil)
		if err == nil && statusCode < 400 {
			_ = json.Unmarshal(resBytes, &acapyRecord)
		}
	}

	coll := db.Collection("supported_credentials")
	var localRecord SupportedCredential
	errLocal := coll.FindOne(c.Request.Context(), bson.M{"supported_cred_id": supportedCredID}).Decode(&localRecord)

	if acapyRecord != nil {
		identifier, _ := acapyRecord["identifier"].(string)
		if identifier == "" {
			identifier = localRecord.Identifier
		}
		if identifier == "" {
			identifier = supportedCredID
		}
		vct, _ := acapyRecord["vct"].(string)
		if vct == "" {
			vct = localRecord.VCT
		}
		format, _ := acapyRecord["format"].(string)
		if format == "" {
			format = localRecord.Format
		}
		if format == "" {
			format = "vc+sd-jwt"
		}
		metadata, _ := acapyRecord["credential_metadata"].(map[string]interface{})
		if metadata == nil {
			metadata = localRecord.CredentialMetadata
		}

		updateDoc := bson.M{
			"supported_cred_id":   supportedCredID,
			"identifier":          identifier,
			"vct":                 vct,
			"format":              format,
			"credential_metadata": metadata,
			"raw_record":          acapyRecord,
			"updatedAt":           time.Now(),
		}
		opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
		_ = coll.FindOneAndUpdate(c.Request.Context(), bson.M{"supported_cred_id": supportedCredID}, bson.M{"$set": updateDoc}, opts).Decode(&localRecord)
	}

	if errLocal != nil && acapyRecord == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Supported credential record not found"})
		return
	}

	if localRecord.SupportedCredID != "" {
		c.JSON(http.StatusOK, localRecord)
	} else {
		c.JSON(http.StatusOK, acapyRecord)
	}
}

// --- EXCHANGE ENDPOINTS ---

func handleCreateExchange(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var reqBody map[string]interface{}
	if err := c.ShouldBindJSON(&reqBody); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	supportedCredID, _ := reqBody["supported_cred_id"].(string)
	credSubject, _ := reqBody["credential_subject"].(map[string]interface{})
	if supportedCredID == "" || credSubject == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "supported_cred_id and credential_subject are required"})
		return
	}

	payload := map[string]interface{}{
		"supported_cred_id":  supportedCredID,
		"credential_subject": credSubject,
	}
	if pin, ok := reqBody["pin"].(string); ok && pin != "" {
		payload["pin"] = pin
	}
	if did, ok := reqBody["did"].(string); ok && did != "" {
		payload["did"] = did
	}
	if vm, ok := reqBody["verification_method"].(string); ok && vm != "" {
		payload["verification_method"] = vm
	} else {
		if did, ok := reqBody["did"].(string); ok && did != "" {
			verificationMethodID := "0"
			if strings.HasPrefix(did, "did:key:") {
				verificationMethodID = strings.TrimPrefix(did, "did:key:")
			}
			payload["verification_method"] = did + "#" + verificationMethodID
		}
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vci/exchange/create", payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var exchangeRecord map[string]interface{}
	_ = json.Unmarshal(resBytes, &exchangeRecord)
	exchangeID, _ := exchangeRecord["exchange_id"].(string)

	var credentialOffer string
	var offerData interface{}

	offerBytes, offerCode, offerErr := client.DoRequest(c.Request.Context(), "GET", fmt.Sprintf("/oid4vci/credential-offer?exchange_id=%s", exchangeID), nil, nil)
	if offerErr == nil && offerCode < 400 {
		var oData map[string]interface{}
		if json.Unmarshal(offerBytes, &oData) == nil {
			offerData = oData
			if co, ok := oData["credential_offer"].(string); ok {
				credentialOffer = co
			}
		} else {
			credentialOffer = string(offerBytes)
			offerData = credentialOffer
		}
	}

	state, _ := exchangeRecord["state"].(string)
	if state == "" {
		state = "offer"
	}

	now := time.Now()
	savedExchange := ExchangeRecord{
		ExchangeID:        exchangeID,
		SupportedCredID:   supportedCredID,
		CredentialSubject: credSubject,
		CredentialOffer:   credentialOffer,
		State:             state,
		Status:            state,
		RequestPayload:    payload,
		OfferData:         offerData,
		RawRecord:         exchangeRecord,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	coll := db.Collection("exchange_records")
	_, _ = coll.InsertOne(c.Request.Context(), savedExchange)

	c.JSON(http.StatusOK, gin.H{
		"success":          true,
		"exchange_id":      exchangeID,
		"credential_offer": credentialOffer,
		"exchangeRecord":   savedExchange,
		"offerData":        offerData,
	})
}

func handleGetCredentialOffer(c *gin.Context) {
	exchangeID := c.Query("exchange_id")
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "GET", fmt.Sprintf("/oid4vci/credential-offer?exchange_id=%s", exchangeID), nil, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var respData interface{}
	if json.Unmarshal(resBytes, &respData) == nil {
		c.JSON(http.StatusOK, respData)
	} else {
		c.String(http.StatusOK, string(resBytes))
	}
}

func handleGetExchangeRecords(c *gin.Context) {
	coll := db.Collection("exchange_records")
	opts := options.Find().SetSort(bson.M{"createdAt": -1})
	cursor, err := coll.Find(c.Request.Context(), bson.M{}, opts)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer cursor.Close(c.Request.Context())

	var records []ExchangeRecord
	if err := cursor.All(c.Request.Context(), &records); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if records == nil {
		records = []ExchangeRecord{}
	}

	c.JSON(http.StatusOK, records)
}

// --- OID4VP ENDPOINTS ---

func handleCreateDcqlQuery(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vp/dcql/queries", body, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var respData interface{}
	_ = json.Unmarshal(resBytes, &respData)
	c.JSON(http.StatusOK, respData)
}

func handleCreatePresentationDef(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	presDefVal, hasPresDef := body["pres_def"]
	if !hasPresDef {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pres_def object is required"})
		return
	}

	payload := body
	if pMap, ok := presDefVal.(map[string]interface{}); ok && pMap["pres_def"] != nil {
		payload = pMap
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vp/presentation-definition", payload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var resData map[string]interface{}
	_ = json.Unmarshal(resBytes, &resData)
	presDefID, _ := resData["pres_def_id"].(string)

	c.JSON(http.StatusOK, gin.H{
		"success":       true,
		"pres_def_id":   presDefID,
		"acapyResponse": resData,
	})
}

func handleCreatePresentationReq(c *gin.Context) {
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	var body map[string]interface{}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	presDefID, _ := body["pres_def_id"].(string)
	dcqlQueryID, _ := body["dcql_query_id"].(string)
	// vpFormats := body["vp_formats"]
	presDefObj := body["pres_def"]

	// if vpFormats == nil {
	// 	vpFormats = map[string]interface{}{
	// 		"vc+sd-jwt": map[string]interface{}{
	// 			"sd-jwt_alg_values": []string{"ES256", "ES384"},
	// 			"kb-jwt_alg_values": []string{"ES256", "ES384"},
	// 		},
	// 	}
	// }

	if presDefID == "" && presDefObj != nil && dcqlQueryID == "" {
		payload := map[string]interface{}{"pres_def": presDefObj}
		if pMap, ok := presDefObj.(map[string]interface{}); ok && pMap["pres_def"] != nil {
			payload = pMap
		}
		pdBytes, pdCode, pdErr := client.DoRequest(c.Request.Context(), "POST", "/oid4vp/presentation-definition", payload, nil)
		if pdErr == nil && pdCode < 400 {
			var pdRes map[string]interface{}
			if json.Unmarshal(pdBytes, &pdRes) == nil {
				if id, ok := pdRes["pres_def_id"].(string); ok {
					presDefID = id
				} else if pd, ok := pdRes["pres_def"].(map[string]interface{}); ok {
					if id, ok := pd["id"].(string); ok {
						presDefID = id
					}
				}
			}
		}
	}

	if presDefID == "" && dcqlQueryID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Either pres_def_id, pres_def, or dcql_query_id is required"})
		return
	}

	reqPayload := map[string]interface{}{
		"vp_formats": map[string]interface{}{},
	}
	if presDefID != "" {
		reqPayload["pres_def_id"] = presDefID
	}
	if dcqlQueryID != "" {
		reqPayload["dcql_query_id"] = dcqlQueryID
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "POST", "/oid4vp/request", reqPayload, nil)
	if err != nil || statusCode >= 400 {
		c.JSON(statusCode, gin.H{"error": formatErrorMsg(err, resBytes)})
		return
	}

	var data map[string]interface{}
	_ = json.Unmarshal(resBytes, &data)

	presentationID := extractStringPath(data, "presentation_id", "presentation.presentation_id", "request.presentation_id", "request_id", "request.request_id")
	if presentationID == "" {
		presentationID = fmt.Sprintf("pres_%d", time.Now().UnixMilli())
	}
	requestURI := extractStringPath(data, "request_uri", "request.request_uri")

	cacheKey := presDefID
	if cacheKey == "" {
		cacheKey = dcqlQueryID
	}
	presentationCache.Store(cacheKey, map[string]interface{}{
		"presentation_id": presentationID,
		"pres_def_id":     presDefID,
		"dcql_query_id":   dcqlQueryID,
		"request_uri":     requestURI,
		"data":            data,
	})
	now := time.Now()
	record := PresentationRecord{
		PresentationID: presentationID,
		PresDefID:      presDefID,
		DCQLQueryID:    dcqlQueryID,
		RequestURI:     requestURI,
		RawRecord:      data,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var saved PresentationRecord
	if err := db.Collection("presentation_records").FindOneAndUpdate(c.Request.Context(), bson.M{"presentation_id": presentationID}, bson.M{"$set": record}, opts).Decode(&saved); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "presentation request created but could not be saved: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success":         true,
		"presentation_id": presentationID,
		"request_uri":     requestURI,
		"raw":             data,
	})
}

func extractStringPath(data map[string]interface{}, paths ...string) string {
	for _, path := range paths {
		parts := strings.Split(path, ".")
		var curr interface{} = data
		found := true
		for _, part := range parts {
			if m, ok := curr.(map[string]interface{}); ok {
				curr = m[part]
			} else {
				found = false
				break
			}
		}
		if found {
			if s, ok := curr.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func handleGetPresentationRecordByID(c *gin.Context) {
	presentationID := c.Param("presentation_id")
	coll := db.Collection("presentation_records")
	var existing PresentationRecord
	errFind := coll.FindOne(c.Request.Context(), bson.M{"presentation_id": presentationID}).Decode(&existing)
	if errFind == nil && (existing.Status == "presentation-valid" || existing.Status == "presentation-invalid") {
		// Terminal verified status already stored in MongoDB via webhook, avoid querying ACA-Py
		c.JSON(http.StatusOK, presentationRecordResponse(existing))
		return
	}

	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err != nil {
		returnCachedPresentation(c, presentationID, err.Error())
		return
	}

	resBytes, statusCode, err := client.DoRequest(c.Request.Context(), "GET", fmt.Sprintf("/oid4vp/presentation/%s", presentationID), nil, nil)
	if err != nil || statusCode >= 400 {
		returnCachedPresentation(c, presentationID, formatErrorMsg(err, resBytes))
		return
	}

	var respData map[string]interface{}
	_ = json.Unmarshal(resBytes, &respData)
	if respData == nil {
		respData = map[string]interface{}{}
	}
	record := PresentationRecord{PresentationID: presentationID, RawRecord: respData, UpdatedAt: time.Now()}
	if status, ok := respData["status"].(string); ok {
		record.Status = status
	} else if state, ok := respData["state"].(string); ok {
		record.Status = state
	}
	if v, ok := respData["verified"].(bool); ok {
		record.Verified = &v
	}
	if errs, ok := respData["errors"]; ok {
		record.Errors = errs
	}
	if claims := respData["verified_claims"]; claims != nil {
		record.VerifiedClaims = claims
	} else if claims := respData["matched_credentials"]; claims != nil {
		record.VerifiedClaims = claims
	}
	if existing.CreatedAt.IsZero() {
		record.CreatedAt = time.Now()
	} else {
		record.CreatedAt = existing.CreatedAt
		record.PresDefID = existing.PresDefID
		record.DCQLQueryID = existing.DCQLQueryID
		record.RequestURI = existing.RequestURI
		if record.VerifiedClaims == nil {
			record.VerifiedClaims = existing.VerifiedClaims
		}
		if record.Verified == nil {
			record.Verified = existing.Verified
		}
	}
	opts := options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)
	var saved PresentationRecord
	if err := coll.FindOneAndUpdate(c.Request.Context(), bson.M{"presentation_id": presentationID}, bson.M{"$set": record}, opts).Decode(&saved); err == nil {
		c.JSON(http.StatusOK, presentationRecordResponse(saved))
		return
	}
	c.JSON(http.StatusOK, respData)
}

func handleGetPresentationRecords(c *gin.Context) {
	cursor, err := db.Collection("presentation_records").Find(c.Request.Context(), bson.M{}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	defer cursor.Close(c.Request.Context())
	records := make([]PresentationRecord, 0)
	if err := cursor.All(c.Request.Context(), &records); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	responses := make([]gin.H, 0, len(records))
	for _, record := range records {
		responses = append(responses, presentationRecordResponse(record))
	}
	c.JSON(http.StatusOK, responses)
}

func presentationRecordResponse(record PresentationRecord) gin.H {
	response := gin.H{"presentation_id": record.PresentationID, "status": record.Status, "createdAt": record.CreatedAt, "updatedAt": record.UpdatedAt}
	if record.Verified != nil {
		response["verified"] = *record.Verified
	}
	if record.Errors != nil {
		response["errors"] = record.Errors
	}
	if record.VerifiedClaims != nil {
		response["verified_claims"] = record.VerifiedClaims
	}
	if record.RawRecord != nil {
		response["raw_record"] = record.RawRecord
	}
	if record.PresDefID != "" {
		response["pres_def_id"] = record.PresDefID
	}
	if record.DCQLQueryID != "" {
		response["dcql_query_id"] = record.DCQLQueryID
	}
	if record.RequestURI != "" {
		response["request_uri"] = record.RequestURI
	}
	if raw, ok := record.RawRecord.(map[string]interface{}); ok {
		for key, value := range raw {
			if _, exists := response[key]; !exists {
				response[key] = value
			}
		}
	} else if record.RawRecord != nil {
		response["raw_record"] = record.RawRecord
	}
	return response
}

func returnCachedPresentation(c *gin.Context, presentationID, reason string) {
	var record PresentationRecord
	if err := db.Collection("presentation_records").FindOne(c.Request.Context(), bson.M{"presentation_id": presentationID}).Decode(&record); err == nil {
		c.JSON(http.StatusOK, presentationRecordResponse(record))
		return
	}
	c.JSON(http.StatusBadGateway, gin.H{"error": reason})
}

func handleDeletePresentationRecord(c *gin.Context) {
	presentationID := c.Param("presentation_id")
	client, _, err := getAcapyClient(c.Request.Context(), nil)
	if err == nil {
		_, _, _ = client.DoRequest(c.Request.Context(), "DELETE", fmt.Sprintf("/oid4vp/presentation/%s", presentationID), nil, nil)
	}
	_, _ = db.Collection("presentation_records").DeleteOne(c.Request.Context(), bson.M{"presentation_id": presentationID})

	c.JSON(http.StatusOK, gin.H{
		"success":         true,
		"presentation_id": presentationID,
	})
}
