// Adapted from xiangking/sub2api-kiro (9541e0e9fb), LGPL-3.0-or-later.
package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sync/singleflight"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/kiro"
	"github.com/Wei-Shaw/sub2api/internal/util/responseheaders"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
)

func (s *GatewayService) forwardKiro(ctx context.Context, c *gin.Context, account *Account, parsed *ParsedRequest, startTime time.Time) (*ForwardResult, error) {
	if account == nil || parsed == nil {
		return nil, errors.New("kiro forward: nil account or request")
	}
	return s.forwardKiroBody(ctx, c, account, parsed.Body.Bytes(), parsed, startTime, nil)
}

type kiroStreamConsumer func(*http.Response, string) (*ForwardResult, error)

func (s *GatewayService) forwardKiroBody(ctx context.Context, c *gin.Context, account *Account, body []byte, parsed *ParsedRequest, startTime time.Time, consume kiroStreamConsumer) (*ForwardResult, error) {
	req, err := kiroRequestFromAnthropicBody(body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": "invalid_request_error", "message": "Invalid request body"}})
		return nil, err
	}
	originalModel := req.Model
	if !s.isModelSupportedByAccount(account, originalModel) {
		c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": "invalid_request_error", "message": fmt.Sprintf("model %s is not supported by this Kiro account", originalModel)}})
		return nil, fmt.Errorf("kiro model not supported: %s", originalModel)
	}
	req.Model = account.GetMappedModel(originalModel)
	if strings.TrimSpace(req.Model) == "" {
		req.Model = kiro.DefaultModelName
	}

	client, err := readyKiroClient(ctx, s.accountRepo, account, false)
	if err != nil {
		c.JSON(502, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Kiro authentication failed"}})
		return nil, err
	}
	upstreamReq, upstreamModel, err := client.BuildHTTPRequest(ctx, req)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Failed to build Kiro request"}})
		return nil, err
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	resp, err := s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Kiro upstream request failed"}})
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized && strings.TrimSpace(client.Credentials().RefreshToken) != "" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 2<<20))
		_ = resp.Body.Close()
		latest := *account
		latest.Credentials = map[string]any{"access_token": client.Credentials().AccessToken}
		client, err = readyKiroClient(ctx, s.accountRepo, &latest, true)
		if err != nil {
			c.JSON(502, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Kiro token refresh failed"}})
			return nil, err
		}
		upstreamReq, upstreamModel, err = client.BuildHTTPRequest(ctx, req)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Failed to build Kiro request"}})
			return nil, err
		}
		resp, err = s.httpUpstream.DoWithTLS(upstreamReq, proxyURL, account.ID, account.Concurrency, s.tlsFPProfileService.ResolveTLSProfile(account))
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Kiro upstream request failed"}})
			return nil, err
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if isKiroContextLimit(resp.StatusCode, body) {
			c.JSON(http.StatusBadRequest, gin.H{"type": "error", "error": gin.H{"type": "invalid_request_error", "message": "prompt exceeds the Kiro context limit"}})
			return nil, fmt.Errorf("kiro context limit exceeded")
		}
		upstreamStatus := normalizeKiroUpstreamStatus(resp.StatusCode, body)
		if s.shouldFailoverUpstreamError(upstreamStatus) {
			return nil, &UpstreamFailoverError{StatusCode: upstreamStatus, ResponseBody: body}
		}
		if upstreamStatus == http.StatusTooManyRequests {
			c.JSON(http.StatusTooManyRequests, gin.H{"type": "error", "error": gin.H{"type": "rate_limit_error", "message": "Upstream rate limit exceeded, please retry later"}})
			return nil, fmt.Errorf("kiro upstream error: %d", upstreamStatus)
		}
		c.JSON(mapUpstreamStatusCode(upstreamStatus), gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Kiro upstream request failed"}})
		return nil, fmt.Errorf("kiro upstream error: %d", upstreamStatus)
	}

	if parsed != nil && parsed.OnUpstreamAccepted != nil {
		parsed.OnUpstreamAccepted()
	}

	inputTokens := (len([]rune(string(body))) + 3) / 4
	if consume != nil {
		reader, writer := io.Pipe()
		converted := &http.Response{StatusCode: 200, Header: make(http.Header), Body: reader}
		converted.Header.Set("Content-Type", "text/event-stream")
		converted.Header.Set("X-Request-ID", kiroRequestID(resp))
		streamCtx, cancel := context.WithCancel(ctx)
		var streamUsage ClaudeUsage
		done := make(chan error, 1)
		go func() {
			var streamErr error
			streamUsage, _, _, streamErr = s.handleKiroClaudeStream(streamCtx, writer, func() {}, resp, originalModel, startTime, inputTokens)
			writer.CloseWithError(streamErr)
			done <- streamErr
		}()
		result, consumeErr := consume(converted, upstreamModel)
		cancel()
		reader.Close()
		streamErr := <-done
		if result != nil {
			result.Usage.KiroCredits = streamUsage.KiroCredits
		}
		if consumeErr != nil {
			return result, consumeErr
		}
		return result, streamErr
	}
	if req.Stream {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("X-Accel-Buffering", "no")
		c.Status(200)
		usage, firstTokenMs, clientDisconnect, err := s.handleKiroClaudeStream(ctx, c.Writer, c.Writer.Flush, resp, originalModel, startTime, inputTokens)
		if err != nil {
			return nil, err
		}
		return &ForwardResult{
			RequestID:        kiroRequestID(resp),
			Usage:            usage,
			Model:            originalModel,
			UpstreamModel:    upstreamModel,
			Stream:           true,
			Duration:         time.Since(startTime),
			FirstTokenMs:     firstTokenMs,
			ClientDisconnect: clientDisconnect,
		}, nil
	}

	kiroResp, err := readKiroResponse(resp)
	if err != nil {
		c.JSON(502, gin.H{"type": "error", "error": gin.H{"type": "upstream_error", "message": "Invalid Kiro response"}})
		return nil, err
	}
	kiroResp.Usage.InputTokens = inputTokens
	usage := ClaudeUsage{InputTokens: kiroResp.Usage.InputTokens, OutputTokens: kiroResp.Usage.OutputTokens, KiroCredits: kiroResp.Usage.Credits}
	out := apicompat.AnthropicResponse{
		ID:         "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24],
		Type:       "message",
		Role:       "assistant",
		Model:      originalModel,
		StopReason: apicompat.AnthropicStopReasonPtr(defaultString(kiroResp.StopReason, "end_turn")),
		Usage: apicompat.AnthropicUsage{
			InputTokens:  usage.InputTokens,
			OutputTokens: usage.OutputTokens,
		},
	}
	if kiroResp.Content != "" {
		out.Content = append(out.Content, apicompat.AnthropicContentBlock{Type: "text", Text: kiroResp.Content})
	}
	for _, tool := range kiroResp.Tools {
		out.Content = append(out.Content, apicompat.AnthropicContentBlock{Type: "tool_use", ID: tool.ToolUseID, Name: tool.Name, Input: json.RawMessage(tool.Input)})
	}
	payload, _ := json.Marshal(out)
	if s.responseHeaderFilter != nil {
		responseheaders.WriteFilteredHeaders(c.Writer.Header(), resp.Header, s.responseHeaderFilter)
	}
	c.Data(http.StatusOK, "application/json", payload)
	return &ForwardResult{
		RequestID:     kiroRequestID(resp),
		Usage:         usage,
		Model:         originalModel,
		UpstreamModel: upstreamModel,
		Stream:        false,
		Duration:      time.Since(startTime),
	}, nil
}

func readKiroResponse(resp *http.Response) (kiro.Response, error) {
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return kiro.Response{}, err
	}
	if len(data) > limit {
		return kiro.Response{}, errors.New("Kiro response too large")
	}
	return kiro.ParseResponse(data, isKiroEventStreamResponse(resp.Header))
}

func (s *GatewayService) handleKiroClaudeStream(ctx context.Context, writer io.Writer, flush func(), resp *http.Response, originalModel string, startTime time.Time, inputTokens int) (ClaudeUsage, *int, bool, error) {
	messageID := "msg_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24]
	write := func(event string, data any) bool {
		b, _ := json.Marshal(data)
		if _, err := fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return true
		}
		flush()
		return false
	}
	usage := ClaudeUsage{InputTokens: inputTokens}
	if write("message_start", gin.H{"type": "message_start", "message": gin.H{
		"id": messageID, "type": "message", "role": "assistant", "content": []any{}, "model": originalModel,
		"stop_reason": nil, "stop_sequence": nil, "usage": gin.H{"input_tokens": inputTokens, "output_tokens": 0},
	}}) {
		return usage, nil, true, nil
	}
	if write("content_block_start", gin.H{"type": "content_block_start", "index": 0, "content_block": gin.H{"type": "text", "text": ""}}) {
		return usage, nil, true, nil
	}

	var firstTokenMs *int
	var outputRunes int
	blockIndex := 0
	currentBlockType := "text"
	currentToolUseID := ""
	toolUseSeen := false
	toolBlockOpen := true
	textBlockOpen := true
	openToolBlock := func(tool *kiro.ToolUse) bool {
		if tool == nil {
			return false
		}
		blockIndex++
		currentBlockType = "tool"
		currentToolUseID = tool.ToolUseID
		toolBlockOpen = true
		toolUseSeen = true
		return write("content_block_start", gin.H{
			"type":  "content_block_start",
			"index": blockIndex,
			"content_block": gin.H{
				"type":  "tool_use",
				"id":    tool.ToolUseID,
				"name":  tool.Name,
				"input": gin.H{},
			},
		})
	}
	openTextBlock := func() bool {
		blockIndex++
		currentBlockType = "text"
		currentToolUseID = ""
		textBlockOpen = true
		return write("content_block_start", gin.H{
			"type":  "content_block_start",
			"index": blockIndex,
			"content_block": gin.H{
				"type": "text",
				"text": "",
			},
		})
	}
	stopCurrentBlock := func() bool {
		if currentBlockType == "tool" && toolBlockOpen {
			if write("content_block_stop", gin.H{"type": "content_block_stop", "index": blockIndex}) {
				return true
			}
			toolBlockOpen = false
		}
		if currentBlockType == "text" && textBlockOpen {
			if write("content_block_stop", gin.H{"type": "content_block_stop", "index": blockIndex}) {
				return true
			}
			textBlockOpen = false
		}
		currentBlockType = ""
		currentToolUseID = ""
		return false
	}
	handleEvent := func(event kiro.StreamEvent) bool {
		if firstTokenMs == nil && (event.Type == "content" || event.Type == "toolUse" || event.Type == "toolUseInput" || event.Type == "toolUseStop" || event.Type == "contextUsage") {
			ms := int(time.Since(startTime).Milliseconds())
			firstTokenMs = &ms
		}
		switch event.Type {
		case "metering":
			kiro.AddCredits(&usage.KiroCredits, event.Credits)
			return false
		case "content":
			if event.Content == "" {
				return false
			}
			if currentBlockType == "tool" {
				if stopCurrentBlock() {
					return true
				}
				if openTextBlock() {
					return true
				}
			} else if currentBlockType == "" {
				if openTextBlock() {
					return true
				}
			}
			outputRunes += len([]rune(event.Content))
			return write("content_block_delta", gin.H{"type": "content_block_delta", "index": blockIndex, "delta": gin.H{"type": "text_delta", "text": event.Content}})
		case "toolUse":
			if event.ToolUse == nil {
				return false
			}
			if currentBlockType == "text" && textBlockOpen || currentBlockType == "tool" && currentToolUseID != event.ToolUse.ToolUseID {
				if stopCurrentBlock() {
					return true
				}
			}
			if currentBlockType != "tool" || !toolBlockOpen || currentToolUseID != event.ToolUse.ToolUseID {
				if openToolBlock(event.ToolUse) {
					return true
				}
			}
			outputRunes += len([]rune(event.ToolUse.Input))
			if event.ToolUse.Input != "" {
				if write("content_block_delta", gin.H{
					"type":  "content_block_delta",
					"index": blockIndex,
					"delta": gin.H{"type": "input_json_delta", "partial_json": event.ToolUse.Input},
				}) {
					return true
				}
			}
			if event.ToolUse.Stop {
				if write("content_block_stop", gin.H{"type": "content_block_stop", "index": blockIndex}) {
					return true
				}
				toolBlockOpen = false
				currentBlockType = ""
				currentToolUseID = ""
			}
			return false
		case "toolUseInput":
			outputRunes += len([]rune(event.Input))
			if event.Input == "" {
				return false
			}
			if currentBlockType != "tool" || !toolBlockOpen {
				return false
			}
			return write("content_block_delta", gin.H{
				"type":  "content_block_delta",
				"index": blockIndex,
				"delta": gin.H{"type": "input_json_delta", "partial_json": event.Input},
			})
		case "toolUseStop":
			if currentBlockType != "tool" || !toolBlockOpen {
				return false
			}
			if write("content_block_stop", gin.H{"type": "content_block_stop", "index": blockIndex}) {
				return true
			}
			toolBlockOpen = false
			currentBlockType = ""
			currentToolUseID = ""
			return false
		case "contextUsage":
			return false
		default:
			return false
		}
	}

	if isKiroEventStreamResponse(resp.Header) {
		type streamEvent struct {
			event kiro.StreamEvent
			err   error
		}
		events := make(chan streamEvent, 16)
		done := make(chan struct{})
		sendEvent := func(ev streamEvent) bool {
			select {
			case events <- ev:
				return true
			case <-done:
				return false
			}
		}
		go func() {
			defer close(events)
			decoder := kiro.NewEventStreamDecoder(resp.Body)
			for {
				event, err := decoder.Decode()
				if err != nil {
					if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
						return
					}
					_ = sendEvent(streamEvent{err: err})
					return
				}
				if !sendEvent(streamEvent{event: event}) {
					return
				}
			}
		}()
		defer close(done)

		keepaliveInterval := time.Duration(0)
		if s.cfg != nil && s.cfg.Gateway.StreamKeepaliveInterval > 0 {
			keepaliveInterval = time.Duration(s.cfg.Gateway.StreamKeepaliveInterval) * time.Second
		}
		var keepaliveTicker *time.Ticker
		if keepaliveInterval > 0 {
			keepaliveTicker = time.NewTicker(keepaliveInterval)
			defer keepaliveTicker.Stop()
		}
		var keepaliveCh <-chan time.Time
		if keepaliveTicker != nil {
			keepaliveCh = keepaliveTicker.C
		}
		lastDataAt := time.Now()

		streamDone := false
	streamLoop:
		for {
			select {
			case <-ctx.Done():
				return usage, firstTokenMs, true, nil
			case ev, ok := <-events:
				if !ok {
					streamDone = true
					break streamLoop
				}
				if ev.err != nil {
					return usage, firstTokenMs, false, ev.err
				}
				lastDataAt = time.Now()
				if handleEvent(ev.event) {
					return usage, firstTokenMs, true, nil
				}
			case <-keepaliveCh:
				if keepaliveInterval <= 0 || time.Since(lastDataAt) < keepaliveInterval {
					continue
				}
				if _, err := fmt.Fprint(writer, "event: ping\ndata: {\"type\": \"ping\"}\n\n"); err != nil {
					return usage, firstTokenMs, true, nil
				}
				flush()
			}
		}
		if !streamDone {
			return usage, firstTokenMs, false, errors.New("kiro stream ended unexpectedly")
		}
	} else {
		var buffer string
		scanner := bufio.NewScanner(resp.Body)
		maxLineSize := defaultMaxLineSize
		if s.cfg != nil && s.cfg.Gateway.MaxLineSize > 0 {
			maxLineSize = s.cfg.Gateway.MaxLineSize
		}
		scanner.Buffer(make([]byte, 0, 64*1024), maxLineSize)
		for scanner.Scan() {
			select {
			case <-ctx.Done():
				return usage, firstTokenMs, true, nil
			default:
			}
			buffer += scanner.Text()
			if len(buffer) > maxLineSize {
				return usage, firstTokenMs, false, errors.New("Kiro stream event too large")
			}
			events, remaining := kiro.ParseEventStreamBuffer(buffer)
			buffer = remaining
			for _, event := range events {
				if handleEvent(event) {
					return usage, firstTokenMs, true, nil
				}
			}
		}
		if err := scanner.Err(); err != nil {
			return usage, firstTokenMs, false, err
		}
	}
	if !toolUseSeen && outputRunes == 0 {
		return usage, firstTokenMs, false, errors.New("empty Kiro stream")
	}
	usage.OutputTokens = (outputRunes + 3) / 4
	stopReason := "end_turn"
	if toolUseSeen {
		stopReason = "tool_use"
	}
	if currentBlockType != "" {
		if write("content_block_stop", gin.H{"type": "content_block_stop", "index": blockIndex}) {
			return usage, firstTokenMs, true, nil
		}
	}
	if write("message_delta", gin.H{"type": "message_delta", "delta": gin.H{"stop_reason": stopReason, "stop_sequence": nil}, "usage": gin.H{"output_tokens": usage.OutputTokens}}) {
		return usage, firstTokenMs, true, nil
	}
	_ = write("message_stop", gin.H{"type": "message_stop"})
	return usage, firstTokenMs, false, nil
}

func isKiroEventStreamResponse(header http.Header) bool {
	contentType := strings.ToLower(header.Get("Content-Type"))
	return strings.Contains(contentType, "application/vnd.amazon.eventstream")
}

func kiroRequestFromAnthropicBody(body []byte) (kiro.Request, error) {
	var req struct {
		Model    string          `json:"model"`
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools       []kiro.Tool `json:"tools"`
		Stream      bool        `json:"stream"`
		MaxTokens   int         `json:"max_tokens"`
		Temperature *float64    `json:"temperature"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return kiro.Request{}, err
	}
	out := kiro.Request{
		Model:       req.Model,
		System:      req.System,
		Tools:       req.Tools,
		Stream:      req.Stream,
		MaxTokens:   req.MaxTokens,
		Temperature: req.Temperature,
	}
	out.Messages = make([]kiro.Message, 0, len(req.Messages))
	for _, msg := range req.Messages {
		out.Messages = append(out.Messages, kiro.Message{Role: msg.Role, Content: msg.Content})
	}
	return out, nil
}

func kiroCredentialsFromAccount(account *Account) kiro.Credentials {
	return kiro.Credentials{
		UUID:                  account.GetCredential("uuid"),
		AccessToken:           firstCredential(account, "access_token", "accessToken"),
		RefreshToken:          firstCredential(account, "refresh_token", "refreshToken"),
		ClientID:              firstCredential(account, "client_id", "clientId"),
		ClientSecret:          firstCredential(account, "client_secret", "clientSecret"),
		ClientSecretExpiresAt: account.GetCredentialAsInt64("client_secret_expires_at"),
		AuthMethod:            firstCredential(account, "auth_method", "authMethod"),
		ExpiresAt:             firstCredential(account, "expires_at", "expiresAt"),
		ProfileARN:            firstCredential(account, "profile_arn", "profileArn"),
		Region:                defaultString(account.GetCredential("region"), kiro.DefaultRegion),
	}
}

func validateKiroAccount(platform string, credentials map[string]any) error {
	if platform != PlatformAnthropic {
		return errors.New("Kiro requires the Anthropic platform")
	}
	c := kiroCredentialsFromAccount(&Account{Credentials: credentials})
	if !kiro.ValidRegion(c.Region) {
		return errors.New("invalid Kiro region")
	}
	if c.AccessToken == "" && c.RefreshToken == "" {
		return errors.New("Kiro requires an access token or refresh token")
	}
	switch c.AuthMethod {
	case "", "social":
	case "IdC", "builder-id":
		if c.RefreshToken != "" && (c.ClientID == "" || c.ClientSecret == "") {
			return errors.New("Kiro OIDC requires client_id and client_secret")
		}
	default:
		return errors.New("invalid Kiro auth method")
	}
	return nil
}

var kiroRefreshFlight singleflight.Group

func readyKiroClient(ctx context.Context, repo AccountRepository, account *Account, force bool) (*kiro.Client, error) {
	if !account.IsKiro() {
		return nil, errors.New("expected a Kiro account")
	}
	old := kiroCredentialsFromAccount(account)
	client, err := newKiroClient(account, old)
	if err != nil {
		return nil, err
	}
	if !force && !client.NeedsRefresh() {
		if old.AccessToken == "" {
			return nil, errors.New("missing Kiro access token")
		}
		return client, nil
	}
	result, err, _ := kiroRefreshFlight.Do(fmt.Sprint(account.ID), func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		current, err := repo.GetByID(refreshCtx, account.ID)
		if err != nil {
			return nil, err
		}
		if !current.IsKiro() {
			return nil, errors.New("Kiro account unavailable")
		}
		fresh, err := newKiroClient(current, kiroCredentialsFromAccount(current))
		if err != nil {
			return nil, err
		}
		var r kiro.RefreshResult
		if force && fresh.Credentials().AccessToken == old.AccessToken {
			r, err = fresh.ForceRefreshAccessToken(refreshCtx)
		} else {
			r, err = fresh.EnsureAccessToken(refreshCtx)
		}
		if err != nil {
			return nil, errors.New("Kiro access token refresh failed")
		}
		if r.Refreshed {
			if err = persistKiroCredentials(refreshCtx, repo, current, r.Credentials); err != nil {
				return nil, fmt.Errorf("save Kiro credentials: %w", err)
			}
		}
		return r.Credentials, nil
	})
	if err != nil {
		return nil, err
	}
	return newKiroClient(account, result.(kiro.Credentials))
}

func persistKiroCredentials(ctx context.Context, repo AccountRepository, account *Account, creds kiro.Credentials) error {
	next := shallowCopyMap(account.Credentials)
	if next == nil {
		next = make(map[string]any)
	}
	next["uuid"] = creds.UUID
	next["access_token"] = creds.AccessToken
	next["refresh_token"] = creds.RefreshToken
	next["client_id"] = creds.ClientID
	next["client_secret"] = creds.ClientSecret
	next["client_secret_expires_at"] = creds.ClientSecretExpiresAt
	next["auth_method"] = creds.AuthMethod
	next["expires_at"] = creds.ExpiresAt
	next["profile_arn"] = creds.ProfileARN
	next["region"] = creds.Region
	updated := *account
	return persistAccountCredentials(ctx, repo, &updated, next)
}

func firstCredential(account *Account, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(account.GetCredential(key)); v != "" {
			return v
		}
	}
	return ""
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return fallback
}

func kiroRequestID(resp *http.Response) string {
	if resp == nil {
		return "generated:" + generateRequestID()
	}
	for _, key := range []string{"x-amzn-requestid", "x-amzn-request-id", "x-request-id"} {
		if v := strings.TrimSpace(resp.Header.Get(key)); v != "" {
			return v
		}
	}
	return "generated:" + generateRequestID()
}

func isKiroContextLimit(status int, body []byte) bool {
	if status != 400 {
		return false
	}
	reason := strings.ToUpper(gjson.GetBytes(body, "reason").String())
	message := strings.ToLower(gjson.GetBytes(body, "message").String())
	return reason == "CONTENT_LENGTH_EXCEEDS_THRESHOLD" ||
		strings.Contains(message, "input is too long") ||
		strings.Contains(message, "too long")
}

func normalizeKiroUpstreamStatus(status int, body []byte) int {
	if status == http.StatusTooManyRequests {
		return status
	}
	if status != http.StatusBadRequest {
		return status
	}
	errType := strings.ToLower(gjson.GetBytes(body, "__type").String())
	reason := strings.ToUpper(gjson.GetBytes(body, "reason").String())
	message := strings.ToLower(gjson.GetBytes(body, "message").String())
	if strings.Contains(errType, "throttlingexception") ||
		reason == "INSUFFICIENT_MODEL_CAPACITY" ||
		strings.Contains(message, "high traffic") ||
		strings.Contains(message, "try again shortly") {
		return http.StatusTooManyRequests
	}
	return status
}

func newKiroClient(account *Account, creds kiro.Credentials) (*kiro.Client, error) {
	if !kiro.ValidRegion(creds.Region) {
		return nil, errors.New("invalid Kiro region")
	}
	if account.ProxyID != nil && account.Proxy == nil {
		return nil, errors.New("Kiro account proxy unavailable")
	}
	client, err := httpclient.GetClient(httpclient.Options{ProxyURL: resolveAccountProxyURL(account), Timeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	hc := *client
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return kiro.NewClient(creds, &hc), nil
}

var kiroPrivateValue = regexp.MustCompile(`(?i)https?://\S+|arn:\S+|\S+@\S+|[a-z0-9_+/=-]{32,}|bearer\s+\S+`)

func kiroTestFailure(resp *http.Response, creds kiro.Credentials) string {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(gjson.GetBytes(body, "message").String()), "this version of kiro is no longer supported") {
		return fmt.Sprintf("Kiro HTTP 400 · Kiro 适配器版本 %s 已停止支持，请更新服务端适配器", kiro.KiroIDEVersion)
	}
	fields := []string{fmt.Sprintf("Kiro HTTP %d", resp.StatusCode)}
	code := firstNonEmpty(resp.Header.Get("X-Amzn-Errortype"), gjson.GetBytes(body, "__type").String(), gjson.GetBytes(body, "code").String())
	for _, v := range []string{code, gjson.GetBytes(body, "reason").String(), gjson.GetBytes(body, "message").String()} {
		if v == "" || len(v) > 512 {
			continue
		}
		for _, private := range []string{creds.AccessToken, creds.RefreshToken, creds.ClientSecret, creds.ClientID, creds.ProfileARN, creds.UUID} {
			if private != "" {
				v = strings.ReplaceAll(v, private, "[redacted]")
			}
		}
		v = kiroPrivateValue.ReplaceAllString(sanitizeUpstreamErrorMessage(v), "[redacted]")
		fields = append(fields, strings.Join(strings.Fields(v), " "))
	}
	return strings.Join(fields, " · ")
}
