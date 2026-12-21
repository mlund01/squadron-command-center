package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/mlund01/squadron-wire/v2/protocol"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = (pongWait * 9) / 10
)

// Connection represents a single WebSocket connection from a squadron instance.
type Connection struct {
	hub         *Hub
	ws          *websocket.Conn
	send        chan []byte
	closed      chan struct{}
	instanceID  string
	workspaceID string

	// Request/response correlation
	mu      sync.Mutex
	pending map[string]chan *protocol.Envelope // requestID → response channel

	// Mission event fan-out for SSE subscribers
	eventMu     sync.Mutex
	eventSubs   map[string][]chan *protocol.MissionEventPayload // missionID → subscriber channels
	eventBuffer map[string][]*protocol.MissionEventPayload      // buffered events before first subscriber

	// Chat event fan-out for SSE subscribers
	chatMu     sync.Mutex
	chatSubs   map[string][]chan *protocol.ChatEventPayload // sessionID → subscriber channels
	chatBuffer map[string][]*protocol.ChatEventPayload      // buffered events before first subscriber

	// Instance-wide human-input event fan-out. Every mission event of
	// type human_input_requested or human_input_resolved is pushed to
	// all listeners on this slice. The SSE endpoint exposes this so the
	// browser gets an instant notification — no polling, no throttling.
	humanInputMu   sync.Mutex
	humanInputSubs []chan *protocol.MissionEventPayload

	// Instance-wide mission-lifecycle notification fan-out + a small ring
	// buffer of recent notifications so a freshly-opened browser can backfill.
	// In-memory only — durable persistence is a future command-center concern.
	// The command center assigns each notification a session-local id so it can
	// be dismissed; the id is not part of the wire protocol.
	notifyMu      sync.Mutex
	notifySubs    []chan *NotificationView
	notifyRecent  []*NotificationView
	notifyCounter uint64
}

// maxRecentNotifications caps the per-instance recent-notification ring buffer.
const maxRecentNotifications = 100

// NotificationView is a mission-lifecycle notification augmented with a
// command-center-assigned id for dismissal. The embedded payload's fields are
// flattened into the JSON the browser receives.
type NotificationView struct {
	ID string `json:"id"`
	*protocol.NotificationPayload
}

// NewConnection creates a new Connection wrapping a WebSocket.
func NewConnection(hub *Hub, ws *websocket.Conn, workspaceID string) *Connection {
	return &Connection{
		hub:         hub,
		ws:          ws,
		workspaceID: workspaceID,
		send:        make(chan []byte, 256),
		closed:      make(chan struct{}),
		pending:     make(map[string]chan *protocol.Envelope),
		eventSubs:   make(map[string][]chan *protocol.MissionEventPayload),
		eventBuffer: make(map[string][]*protocol.MissionEventPayload),
		chatSubs:    make(map[string][]chan *protocol.ChatEventPayload),
		chatBuffer:  make(map[string][]*protocol.ChatEventPayload),
	}
}

// ReadPump reads messages from the WebSocket and dispatches them.
func (c *Connection) ReadPump() {
	defer func() {
		close(c.closed)
		if c.instanceID != "" {
			c.hub.Unregister(c.instanceID, c)
		}
		c.ws.Close()
	}()

	c.ws.SetReadDeadline(time.Now().Add(pongWait))
	c.ws.SetReadLimit(4 << 20)
	c.ws.SetPongHandler(func(string) error {
		c.ws.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	for {
		_, message, err := c.ws.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("WebSocket read error: %v", err)
			}
			return
		}

		var env protocol.Envelope
		if err := json.Unmarshal(message, &env); err != nil {
			log.Printf("Invalid message: %v", err)
			continue
		}

		c.dispatch(&env)
	}
}

// WritePump writes messages from the send channel to the WebSocket.
func (c *Connection) WritePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.ws.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			c.ws.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				c.ws.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.ws.WriteMessage(websocket.TextMessage, message); err != nil {
				return
			}
		case <-ticker.C:
			c.ws.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// Send marshals and queues an envelope for sending.
func (c *Connection) Send(env *protocol.Envelope) (sendErr error) {
	defer func() {
		if r := recover(); r != nil {
			sendErr = fmt.Errorf("connection closed")
		}
	}()
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	c.send <- data
	return nil
}

// SendRequest sends a request and waits for the correlated response.
func (c *Connection) SendRequest(env *protocol.Envelope, timeout time.Duration) (*protocol.Envelope, error) {
	ch := make(chan *protocol.Envelope, 1)

	c.mu.Lock()
	c.pending[env.RequestID] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, env.RequestID)
		c.mu.Unlock()
	}()

	if err := c.Send(env); err != nil {
		return nil, err
	}

	select {
	case resp := <-ch:
		return resp, nil
	case <-time.After(timeout):
		return nil, ErrRequestTimeout
	}
}

// SubscribeMissionEvents returns a channel that receives mission events for the given missionID.
// Any events that arrived before the first subscriber are replayed immediately.
// Call the returned cleanup function to unsubscribe.
func (c *Connection) SubscribeMissionEvents(missionID string) (chan *protocol.MissionEventPayload, func()) {
	ch := make(chan *protocol.MissionEventPayload, 64)
	c.eventMu.Lock()
	// Replay any buffered events
	if buffered, ok := c.eventBuffer[missionID]; ok {
		for _, ev := range buffered {
			ch <- ev
		}
		delete(c.eventBuffer, missionID)
	}
	c.eventSubs[missionID] = append(c.eventSubs[missionID], ch)
	c.eventMu.Unlock()

	cleanup := func() {
		c.eventMu.Lock()
		defer c.eventMu.Unlock()
		subs := c.eventSubs[missionID]
		for i, sub := range subs {
			if sub == ch {
				c.eventSubs[missionID] = append(subs[:i], subs[i+1:]...)
				break
			}
		}
		close(ch)
	}
	return ch, cleanup
}

func (c *Connection) fanOutMissionEvent(env *protocol.Envelope) {
	var payload protocol.MissionEventPayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid mission event payload: %v", err)
		return
	}

	// Feed the instance-wide human-input stream whenever one of those
	// events comes through. Unlike the per-mission path this one never
	// buffers — if no one's listening the event is dropped; if someone
	// is, everyone gets a copy immediately.
	if payload.EventType == protocol.EventHumanInputRequested ||
		payload.EventType == protocol.EventHumanInputResolved ||
		payload.EventType == protocol.EventHumanInputCanceled {
		c.fanOutHumanInputEvent(&payload)
	}

	c.eventMu.Lock()
	subs := c.eventSubs[payload.MissionID]
	if len(subs) == 0 {
		// No subscribers yet — buffer the event for later replay
		c.eventBuffer[payload.MissionID] = append(c.eventBuffer[payload.MissionID], &payload)
		c.eventMu.Unlock()
		return
	}
	c.eventMu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- &payload:
		default:
			// Subscriber too slow, drop event
		}
	}
}

// SubscribeHumanInputEvents registers a channel that receives every
// human_input_requested / human_input_resolved mission event for this
// instance. Used by the SSE endpoint to push alerts to browsers with
// no polling involvement. Call the returned cancel func to unsubscribe.
func (c *Connection) SubscribeHumanInputEvents() (chan *protocol.MissionEventPayload, func()) {
	ch := make(chan *protocol.MissionEventPayload, 32)
	c.humanInputMu.Lock()
	c.humanInputSubs = append(c.humanInputSubs, ch)
	c.humanInputMu.Unlock()

	cleanup := func() {
		c.humanInputMu.Lock()
		defer c.humanInputMu.Unlock()
		for i, sub := range c.humanInputSubs {
			if sub == ch {
				c.humanInputSubs = append(c.humanInputSubs[:i], c.humanInputSubs[i+1:]...)
				break
			}
		}
		close(ch)
	}
	return ch, cleanup
}

func (c *Connection) fanOutHumanInputEvent(payload *protocol.MissionEventPayload) {
	// Hold the lock for the whole fan-out so a concurrent unsubscribe
	// can't close a channel mid-send. Channels are buffered + the send
	// uses a default branch, so iteration stays bounded.
	c.humanInputMu.Lock()
	defer c.humanInputMu.Unlock()
	for _, ch := range c.humanInputSubs {
		select {
		case ch <- payload:
		default:
			// Slow subscriber — drop rather than block the hub.
		}
	}
}

// SubscribeNotifications returns a channel receiving every mission-lifecycle
// notification for this instance, plus a cleanup func.
func (c *Connection) SubscribeNotifications() (chan *NotificationView, func()) {
	ch := make(chan *NotificationView, 32)
	c.notifyMu.Lock()
	c.notifySubs = append(c.notifySubs, ch)
	c.notifyMu.Unlock()

	cleanup := func() {
		c.notifyMu.Lock()
		defer c.notifyMu.Unlock()
		for i, sub := range c.notifySubs {
			if sub == ch {
				c.notifySubs = append(c.notifySubs[:i], c.notifySubs[i+1:]...)
				break
			}
		}
		close(ch)
	}
	return ch, cleanup
}

// RecentNotifications returns a copy of the recent-notification ring buffer,
// newest last.
func (c *Connection) RecentNotifications() []*NotificationView {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	out := make([]*NotificationView, 0, len(c.notifyRecent))
	return append(out, c.notifyRecent...)
}

// DismissNotification removes a notification from the in-memory buffer by id.
// Session-scoped: it clears the operator's current view, not durable state.
func (c *Connection) DismissNotification(id string) {
	c.notifyMu.Lock()
	defer c.notifyMu.Unlock()
	for i, n := range c.notifyRecent {
		if n.ID == id {
			c.notifyRecent = append(c.notifyRecent[:i], c.notifyRecent[i+1:]...)
			return
		}
	}
}

func (c *Connection) fanOutNotification(env *protocol.Envelope) {
	var payload protocol.NotificationPayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid notification payload: %v", err)
		return
	}

	c.notifyMu.Lock()
	c.notifyCounter++
	view := &NotificationView{
		ID:                  fmt.Sprintf("n-%d", c.notifyCounter),
		NotificationPayload: &payload,
	}
	c.notifyRecent = append(c.notifyRecent, view)
	if len(c.notifyRecent) > maxRecentNotifications {
		c.notifyRecent = c.notifyRecent[len(c.notifyRecent)-maxRecentNotifications:]
	}
	for _, ch := range c.notifySubs {
		select {
		case ch <- view:
		default:
			// Slow subscriber — drop rather than block the hub.
		}
	}
	c.notifyMu.Unlock()
}

func (c *Connection) fanOutMissionComplete(env *protocol.Envelope) {
	var payload protocol.MissionCompletePayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid mission complete payload: %v", err)
		return
	}

	// Send a terminal event to subscribers, then remove them
	terminalEvent := &protocol.MissionEventPayload{
		MissionID: payload.MissionID,
		EventType: protocol.EventMissionCompleted,
		Data: protocol.MissionCompletedData{
			MissionName: payload.MissionID,
		},
	}
	if payload.Status == "failed" || payload.Status == "stopped" {
		terminalEvent.EventType = protocol.EventMissionFailed
		terminalEvent.Data = protocol.MissionFailedData{Error: payload.Error}
	}

	c.eventMu.Lock()
	subs := c.eventSubs[payload.MissionID]
	if len(subs) == 0 {
		// No subscribers — buffer the terminal event too
		c.eventBuffer[payload.MissionID] = append(c.eventBuffer[payload.MissionID], terminalEvent)
		c.eventMu.Unlock()
		return
	}
	delete(c.eventSubs, payload.MissionID)
	c.eventMu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- terminalEvent:
		default:
		}
	}
}

// SubscribeChatEvents returns a channel that receives chat events for the given sessionID.
// Any events that arrived before the first subscriber are replayed immediately.
func (c *Connection) SubscribeChatEvents(sessionID string) (chan *protocol.ChatEventPayload, func()) {
	ch := make(chan *protocol.ChatEventPayload, 128)
	c.chatMu.Lock()
	if buffered, ok := c.chatBuffer[sessionID]; ok {
		for _, ev := range buffered {
			ch <- ev
		}
		delete(c.chatBuffer, sessionID)
	}
	c.chatSubs[sessionID] = append(c.chatSubs[sessionID], ch)
	c.chatMu.Unlock()

	cleanup := func() {
		c.chatMu.Lock()
		defer c.chatMu.Unlock()
		subs := c.chatSubs[sessionID]
		for i, sub := range subs {
			if sub == ch {
				c.chatSubs[sessionID] = append(subs[:i], subs[i+1:]...)
				break
			}
		}
		close(ch)
	}
	return ch, cleanup
}

func (c *Connection) fanOutChatEvent(env *protocol.Envelope) {
	var payload protocol.ChatEventPayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid chat event payload: %v", err)
		return
	}

	c.chatMu.Lock()
	subs := c.chatSubs[payload.SessionID]
	if len(subs) == 0 {
		c.chatBuffer[payload.SessionID] = append(c.chatBuffer[payload.SessionID], &payload)
		c.chatMu.Unlock()
		return
	}
	c.chatMu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- &payload:
		default:
		}
	}
}

func (c *Connection) fanOutChatComplete(env *protocol.Envelope) {
	var payload protocol.ChatCompletePayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid chat complete payload: %v", err)
		return
	}

	// Send a terminal event, then clean up subscribers
	terminalEvent := &protocol.ChatEventPayload{
		SessionID: payload.SessionID,
		EventType: protocol.ChatEventTurnComplete,
	}
	if payload.Status == "error" {
		terminalEvent.EventType = protocol.ChatEventError
		terminalEvent.Data = protocol.ChatErrorData{Message: payload.Error}
	}

	c.chatMu.Lock()
	subs := c.chatSubs[payload.SessionID]
	if len(subs) == 0 {
		c.chatBuffer[payload.SessionID] = append(c.chatBuffer[payload.SessionID], terminalEvent)
		c.chatMu.Unlock()
		return
	}
	delete(c.chatSubs, payload.SessionID)
	c.chatMu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- terminalEvent:
		default:
		}
	}
}

// Close shuts down the connection.
func (c *Connection) Close() {
	close(c.send)
}

// dispatch routes an incoming message by type.
func (c *Connection) dispatch(env *protocol.Envelope) {
	if c.hub.workerAccess != nil && c.instanceID == "" && env.Type != protocol.TypeRegister {
		return
	}
	// If this is a response to a pending request, deliver it
	if env.RequestID != "" {
		c.mu.Lock()
		ch, ok := c.pending[env.RequestID]
		c.mu.Unlock()
		if ok {
			ch <- env
			return
		}
	}

	switch env.Type {
	case protocol.TypeRegister:
		c.handleRegister(env)
	case protocol.TypeHeartbeat:
		c.handleHeartbeat(env)
	case protocol.TypeMissionEvent:
		c.fanOutMissionEvent(env)
	case protocol.TypeMissionComplete:
		c.fanOutMissionComplete(env)
	case protocol.TypeChatEvent:
		c.fanOutChatEvent(env)
	case protocol.TypeChatComplete:
		c.fanOutChatComplete(env)
	case protocol.TypeNotification:
		c.fanOutNotification(env)
	case protocol.TypeReloadConfigResult:
		c.handleReloadConfigResult(env)
	default:
		log.Printf("Unhandled message type: %s", env.Type)
	}
}

func (c *Connection) handleReloadConfigResult(env *protocol.Envelope) {
	if c.instanceID == "" {
		return
	}
	var payload protocol.ReloadConfigResultPayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid reload config result: %v", err)
		return
	}
	if payload.Success {
		c.hub.GetRegistry().UpdateConfig(c.instanceID, payload.Config)
		return
	}
	c.hub.GetRegistry().UpdateConfigState(c.instanceID, false, payload.Error)
}

func (c *Connection) handleRegister(env *protocol.Envelope) {
	if c.instanceID != "" {
		return
	}
	var payload protocol.RegisterPayload
	if err := protocol.DecodePayload(env, &payload); err != nil {
		log.Printf("Invalid register payload: %v", err)
		return
	}
	if c.workspaceID != "" {
		// A control-plane credential already identifies exactly one workspace
		// and that workspace has exactly one runner. Ignore client labels.
		payload.InstanceName = c.workspaceID
	}
	if c.hub.workerAccess != nil {
		if !supportsProtectedVariables(payload.SupportedProtocolVersions, payload.Capabilities) {
			ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{Accepted: false, Reason: "unsupported worker protocol"})
			c.Send(ack)
			return
		}
	}

	// Register in the registry
	instanceID := c.hub.GetRegistry().Register(payload, c.workspaceID)
	c.instanceID = instanceID
	c.hub.Register(instanceID, c)

	// Send ack
	ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeRegisterAck, &protocol.RegisterAckPayload{
		InstanceID:              instanceID,
		WorkspaceID:             c.workspaceID,
		Accepted:                true,
		SelectedProtocolVersion: 1,
		EnabledCapabilities:     enabledWorkerCapabilities(payload.Capabilities),
	})
	c.Send(ack)
	go c.syncWorkspaceRuntime()

	log.Printf("Instance registered: %s (id=%s)", payload.InstanceName, instanceID)

	// Subscribe to global events (mission lifecycle, cost tracking)
	subEnv, _ := protocol.NewRequest(protocol.TypeSubscribe, &protocol.SubscribePayload{
		Scope: "global",
	})
	c.Send(subEnv)
}

func supportsProtectedVariables(versions []int, capabilities []string) bool {
	versionSupported, proofSupported, variablesSupported := false, false, false
	for _, version := range versions {
		versionSupported = versionSupported || version == 1
	}
	for _, capability := range capabilities {
		proofSupported = proofSupported || capability == "worker-dpop"
		variablesSupported = variablesSupported || capability == "sensitive-variables-v1"
	}
	return versionSupported && proofSupported && variablesSupported
}

func enabledWorkerCapabilities(offered []string) []string {
	var enabled []string
	for _, capability := range offered {
		if capability == "worker-dpop" || capability == "mcp-broker" || capability == "sensitive-variables-v1" {
			enabled = append(enabled, capability)
		}
	}
	return enabled
}

func (c *Connection) syncWorkspaceRuntime() {
	c.syncWorkspaceModelConnections()
	c.syncWorkspaceVariables()
}

func (c *Connection) syncWorkspaceModelConnections() {
	store, ok := c.hub.workerStore.(workspaceModelConnectionStore)
	if !ok || c.workspaceID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	connections, err := store.WorkspaceModelConnectionsForRunner(ctx, c.workspaceID)
	if err != nil {
		log.Printf("load workspace model connections: %v", err)
		return
	}
	envelope, err := protocol.NewEvent("sync_model_connections", map[string]any{"connections": connections})
	if err != nil {
		log.Printf("encode workspace model connections: %v", err)
		return
	}
	if err := c.Send(envelope); err != nil {
		log.Printf("sync workspace model connections: %v", err)
	}
}

func (c *Connection) syncWorkspaceVariables() {
	store, ok := c.hub.workerStore.(workspaceVariableStore)
	if !ok || c.workspaceID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	values, err := store.WorkspaceVariablesForRunner(ctx, c.workspaceID)
	if err != nil {
		log.Printf("load workspace variables: %v", err)
		return
	}
	envelope, err := protocol.NewEvent(protocol.TypeSyncVariables, &protocol.SyncVariablesPayload{Values: values})
	if err != nil {
		log.Printf("encode workspace variables: %v", err)
		return
	}
	if err := c.Send(envelope); err != nil {
		log.Printf("sync workspace variables: %v", err)
	}
}

func (c *Connection) handleHeartbeat(env *protocol.Envelope) {
	c.hub.touchWorker(c.workspaceID)
	ack, _ := protocol.NewResponse(env.RequestID, protocol.TypeHeartbeatAck, &protocol.HeartbeatAckPayload{})
	c.Send(ack)
}
