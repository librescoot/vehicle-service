package core

import (
	"context"
	"fmt"
	"io"
	"log"
	"sync"
	"testing"
	"time"

	"github.com/librescoot/librefsm"

	"vehicle-service/internal/fsm"
	"vehicle-service/internal/hardware"
	"vehicle-service/internal/logger"
	"vehicle-service/internal/messaging"
	"vehicle-service/internal/types"
)

// faultCall records one RaiseFault/ClearFault call.
type faultCall struct {
	code        int
	raised      bool
	description string
}

// Mock MessagingClient
type mockMessagingClient struct {
	callbacks messaging.Callbacks
	mu        sync.Mutex // guards the recorded-call slices; runBlinker records from its own goroutine

	// Track method calls
	publishedStates       []types.SystemState
	setHandlebarPositions []bool
	setBrakeStates        []struct {
		side    string
		pressed bool
	}
	setBlinkerSwitches     []string
	setBlinkerStates       []string
	publishedButtonEvents  []string
	publishedSeatboxOpened int
	sendCommands           []struct{ channel, command string }
	publishedMessages      []struct{ channel, message string }
	mainPowerSets          []bool
	enginePowerSets        []bool
	restoreAttemptSets     []string
	restoreAttemptClears   int
	faultCalls             []faultCall
	removedInhibitors      []string

	// Return values
	driveInputs       types.DriveStartInputs
	driveInputsErr    error
	driveStatuses     []string
	vehicleState      types.SystemState
	vehicleStateErr   error
	restoreAttempt    string
	restoreAttemptErr error
	dashboardPower    bool
	dbcUpdating       bool
	otaStatus         string
	otaHeartbeat      string
	hashFieldValue    string
	// hashFields overrides hashFieldValue for a specific "hash/field"; tests that
	// need more than one field at a time set entries here.
	hashFields   map[string]string
	usb0GateSets []bool
	dbcLinkSets  []string
	dbcUSBSets   []bool
	dbcPPPSets   []bool
}

func newMockMessagingClient() *mockMessagingClient {
	return &mockMessagingClient{
		vehicleState: types.StateParked,
	}
}

func (m *mockMessagingClient) SetCallbacks(callbacks messaging.Callbacks) { m.callbacks = callbacks }
func (m *mockMessagingClient) Connect() error                             { return nil }
func (m *mockMessagingClient) StartListening() error                      { return nil }
func (m *mockMessagingClient) Close() error                               { return nil }
func (m *mockMessagingClient) GetVehicleState() (types.SystemState, error) {
	return m.vehicleState, m.vehicleStateErr
}
func (m *mockMessagingClient) SetRestoreAttempt(state string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restoreAttempt = state
	m.restoreAttemptSets = append(m.restoreAttemptSets, state)
	return nil
}

func (m *mockMessagingClient) GetRestoreAttempt() (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.restoreAttempt, m.restoreAttemptErr
}

func (m *mockMessagingClient) ClearRestoreAttempt() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.restoreAttempt = ""
	m.restoreAttemptClears++
	return nil
}

func (m *mockMessagingClient) GetDashboardPower() (bool, error) { return m.dashboardPower, nil }
func (m *mockMessagingClient) SetDashboardPower(enabled bool) error {
	m.dashboardPower = enabled
	return nil
}
func (m *mockMessagingClient) SetBacklightEnabled(enabled bool) error { return nil }
func (m *mockMessagingClient) DeleteDashboardReadyFlag() error        { return nil }
func (m *mockMessagingClient) GetDbcUpdating() (bool, error)          { return m.dbcUpdating, nil }
func (m *mockMessagingClient) SetDbcUpdating(updating bool) error {
	m.dbcUpdating = updating
	return nil
}
func (m *mockMessagingClient) GetOtaStatus(component string) (string, error) { return m.otaStatus, nil }
func (m *mockMessagingClient) GetOtaHeartbeat(component string) (string, error) {
	return m.otaHeartbeat, nil
}
func (m *mockMessagingClient) SetInhibitor(id, inhibitType, why string) error { return nil }
func (m *mockMessagingClient) RemoveInhibitor(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removedInhibitors = append(m.removedInhibitors, id)
	return nil
}
func (m *mockMessagingClient) GetHashField(hash, field string) (string, error) {
	if v, ok := m.hashFields[hash+"/"+field]; ok {
		return v, nil
	}
	return m.hashFieldValue, nil
}
func (m *mockMessagingClient) ReadDriveStartInputs(context.Context) (types.DriveStartInputs, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.driveInputs, m.driveInputsErr
}
func (m *mockMessagingClient) SetDriveStartStatus(status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.driveStatuses = append(m.driveStatuses, status)
	return nil
}
func (m *mockMessagingClient) SetUsb0Gate(open bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usb0GateSets = append(m.usb0GateSets, open)
	return nil
}
func (m *mockMessagingClient) RecordDbcLink(transport string, usbUp, pppUp bool, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dbcLinkSets = append(m.dbcLinkSets, transport)
	m.dbcUSBSets = append(m.dbcUSBSets, usbUp)
	m.dbcPPPSets = append(m.dbcPPPSets, pppUp)
	return nil
}
func (m *mockMessagingClient) PublishAutoStandbyDeadline(deadline time.Time) error { return nil }
func (m *mockMessagingClient) ClearAutoStandbyDeadline() error                     { return nil }
func (m *mockMessagingClient) SetKickstandState(deployed bool) error               { return nil }
func (m *mockMessagingClient) SetHandlebarLockState(locked bool) error             { return nil }
func (m *mockMessagingClient) SetHandlebarLockLatched(locked bool) error           { return nil }
func (m *mockMessagingClient) SetSeatboxLockState(locked bool) error               { return nil }
func (m *mockMessagingClient) SetHornButton(pressed bool) error                    { return nil }
func (m *mockMessagingClient) SetSeatboxButton(pressed bool) error                 { return nil }
func (m *mockMessagingClient) SetMainPower(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mainPowerSets = append(m.mainPowerSets, on)
	return nil
}
func (m *mockMessagingClient) SetEnginePower(on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enginePowerSets = append(m.enginePowerSets, on)
	return nil
}
func (m *mockMessagingClient) SendCommand(channel, command string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendCommands = append(m.sendCommands, struct{ channel, command string }{channel, command})
	return nil
}
func (m *mockMessagingClient) PublishMessage(channel, message string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedMessages = append(m.publishedMessages, struct{ channel, message string }{channel, message})
	return nil
}

func (m *mockMessagingClient) PublishVehicleState(state types.SystemState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedStates = append(m.publishedStates, state)
	return nil
}

func (m *mockMessagingClient) SetBrakeState(side string, pressed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setBrakeStates = append(m.setBrakeStates, struct {
		side    string
		pressed bool
	}{side, pressed})
	return nil
}

func (m *mockMessagingClient) SetHandlebarPosition(isOnPlace bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setHandlebarPositions = append(m.setHandlebarPositions, isOnPlace)
	return nil
}

func (m *mockMessagingClient) SetBlinkerSwitch(state string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setBlinkerSwitches = append(m.setBlinkerSwitches, state)
	return nil
}

func (m *mockMessagingClient) SetBlinkerState(state string, _ int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setBlinkerStates = append(m.setBlinkerStates, state)
	return nil
}

func (m *mockMessagingClient) PublishButtonEvent(event string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishedButtonEvents = append(m.publishedButtonEvents, event)
	return nil
}

func (m *mockMessagingClient) PublishInputEvent(event string) error {
	return nil
}

func (m *mockMessagingClient) PublishSeatboxOpened() error {
	m.publishedSeatboxOpened++
	return nil
}

func (m *mockMessagingClient) RaiseFault(code int, description string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faultCalls = append(m.faultCalls, faultCall{code: code, raised: true, description: description})
	return nil
}

func (m *mockMessagingClient) ClearFault(code int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.faultCalls = append(m.faultCalls, faultCall{code: code, raised: false})
	return nil
}

// faultActive reports whether the last call touching code raised it.
//
// The trap this helper exists to close: the mock records every call, while
// FaultReporter collapses repeats server side. So a test must assert on
// last-write-wins state, never on how many calls were recorded.
func faultActive(m *mockMessagingClient, code int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	active := false
	for _, c := range m.faultCalls {
		if c.code == code {
			active = c.raised
		}
	}
	return active
}

// faultDescription returns the description of the last raise of code.
func faultDescription(m *mockMessagingClient, code int) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	desc := ""
	for _, c := range m.faultCalls {
		if c.code == code && c.raised {
			desc = c.description
		}
	}
	return desc
}

// Mock HardwareIO
type mockHardwareIO struct {
	mu             sync.Mutex // guards recorded calls; runBlinker plays cues from its own goroutine
	digitalOutputs map[string]bool
	digitalInputs  map[string]bool
	inputErrs      map[string]error // per-channel ReadDigitalInput failures
	outputErrs     map[string]error // per-channel WriteDigitalOutput failures
	initialValues  map[string]bool
	inputCallbacks map[string]hardware.InputCallback
	pwmCues        []int
	pwmFades       []struct{ ch, idx int }
	resyncCount    int
	usb0Enabled    []bool
	dbcLinks       hardware.DbcLinks
	dbcLinkErr     error
}

func newMockHardwareIO() *mockHardwareIO {
	return &mockHardwareIO{
		digitalOutputs: make(map[string]bool),
		digitalInputs:  make(map[string]bool),
		initialValues:  make(map[string]bool),
		inputCallbacks: make(map[string]hardware.InputCallback),
	}
}

func (m *mockHardwareIO) Initialize() error { return nil }
func (m *mockHardwareIO) Cleanup()          {}

func (m *mockHardwareIO) ReadDigitalInput(channel string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.inputErrs[channel]; err != nil {
		return false, err
	}
	return m.digitalInputs[channel], nil
}

func (m *mockHardwareIO) ReadDigitalInputDirect(channel string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.digitalInputs[channel], nil
}

func (m *mockHardwareIO) WriteDigitalOutput(channel string, value bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.outputErrs[channel]; err != nil {
		return err
	}
	m.digitalOutputs[channel] = value
	return nil
}

// failOutput makes subsequent writes to channel fail. Reads and writes of
// outputErrs share the mutex WriteDigitalOutput already holds, so a test may
// flip it while the FSM is running.
func (m *mockHardwareIO) failOutput(channel string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.outputErrs == nil {
		m.outputErrs = make(map[string]error)
	}
	if err == nil {
		delete(m.outputErrs, channel)
		return
	}
	m.outputErrs[channel] = err
}

func (m *mockHardwareIO) getDigitalOutput(channel string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.digitalOutputs[channel]
}

func (m *mockHardwareIO) setDigitalOutput(channel string, value bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.digitalOutputs[channel] = value
}

// setDigitalInput, clearDigitalOutputs and setInputErrs exist so tests reach
// the mock's maps through the same mutex the service does. Assigning them
// directly races with any goroutine the test left running: the handlebar
// lock and unlock paths both write outputs from their own goroutines and
// outlive the test body that started them.
func (m *mockHardwareIO) setDigitalInput(channel string, value bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.digitalInputs[channel] = value
}

func (m *mockHardwareIO) clearDigitalOutputs() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.digitalOutputs = make(map[string]bool)
}

func (m *mockHardwareIO) setInputErrs(errs map[string]error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputErrs = errs
}

func (m *mockHardwareIO) SetInitialValue(name string, value bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.initialValues[name] = value
}

// RegisterInputCallback shares the mutex because the service re-registers
// callbacks from its own goroutines: lockHandlebar and cancelHandlebarLock
// both do, and two of those overlapping is enough to race on the map.
func (m *mockHardwareIO) RegisterInputCallback(channel string, callback hardware.InputCallback) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputCallbacks[channel] = callback
}

func (m *mockHardwareIO) SetDebounce(channel string, duration time.Duration) {}

// ResyncInputs snapshots under the mutex and calls the callbacks without it.
// They run service code that writes back through WriteDigitalOutput, which
// takes the same mutex, so holding it across the calls would deadlock.
func (m *mockHardwareIO) ResyncInputs() error {
	m.mu.Lock()
	m.resyncCount++
	type resync struct {
		channel string
		cb      hardware.InputCallback
		value   bool
	}
	pending := make([]resync, 0, len(m.inputCallbacks))
	for channel, cb := range m.inputCallbacks {
		pending = append(pending, resync{channel: channel, cb: cb, value: m.digitalInputs[channel]})
	}
	m.mu.Unlock()

	for _, p := range pending {
		if err := p.cb(p.channel, p.value); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockHardwareIO) PlayPwmCue(idx int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pwmCues = append(m.pwmCues, idx)
	return nil
}

func (m *mockHardwareIO) PlayPwmFade(ch int, idx int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pwmFades = append(m.pwmFades, struct{ ch, idx int }{ch, idx})
	return nil
}

func (m *mockHardwareIO) SetDbcLed(color string, brightness uint8) error { return nil }
func (m *mockHardwareIO) SetUsb0Enabled(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usb0Enabled = append(m.usb0Enabled, enabled)
	return nil
}
func (m *mockHardwareIO) SetPppLinkEnabled(enabled bool) error { return nil }
func (m *mockHardwareIO) DbcLinks() (hardware.DbcLinks, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dbcLinks, m.dbcLinkErr
}

// SimulateInput triggers an input callback
func (m *mockHardwareIO) SimulateInput(channel string, value bool) error {
	if cb, ok := m.inputCallbacks[channel]; ok {
		return cb(channel, value)
	}
	return nil
}

// Test helper
func newTestVehicleSystem() (*VehicleSystem, *mockHardwareIO, *mockMessagingClient) {
	// A real destination, not nil: at LogLevelError every Errorf call actually
	// formats and prints, and a nil *log.Logger panics inside it.
	l := logger.NewLogger(log.New(io.Discard, "", 0), logger.LogLevelError)
	mockIO := newMockHardwareIO()
	mockRedis := newMockMessagingClient()
	system := NewVehicleSystem(mockIO, mockRedis, l)
	// Run background work inline so a test observes the record deterministically.
	system.background = func(f func()) { f() }
	return system, mockIO, mockRedis
}

// ===== Basic Construction Tests =====

func TestNewVehicleSystem(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	if system == nil {
		t.Fatal("NewVehicleSystem returned nil")
	}
	if system.io != mockIO {
		t.Error("io not set correctly")
	}
	if system.redis != mockRedis {
		t.Error("redis not set correctly")
	}
	if system.state != types.StateStandby {
		t.Errorf("Expected initial state StateStandby, got %v", system.state)
	}
}

// ===== Horn Handler Tests =====

func TestHandleHornRequestOn(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	err := system.handleHornRequest(true)
	if err != nil {
		t.Fatalf("handleHornRequest failed: %v", err)
	}
	if !mockIO.getDigitalOutput("horn") {
		t.Error("Expected horn to be on")
	}
}

func TestHandleHornRequestOff(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()
	mockIO.setDigitalOutput("horn", true)

	err := system.handleHornRequest(false)
	if err != nil {
		t.Fatalf("handleHornRequest failed: %v", err)
	}
	if mockIO.getDigitalOutput("horn") {
		t.Error("Expected horn to be off")
	}
}

// ===== Blinker Handler Tests =====

func TestHandleBlinkerRequestOff(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	err := system.handleBlinkerRequest("off")
	if err != nil {
		t.Fatalf("handleBlinkerRequest failed: %v", err)
	}
	if system.getBlinkerState() != BlinkerOff {
		t.Errorf("Expected BlinkerOff, got %v", system.getBlinkerState())
	}
	if len(mockIO.pwmCues) != 1 || mockIO.pwmCues[0] != 9 {
		t.Errorf("Expected PWM cue 9 (LED_BLINK_NONE), got %v", mockIO.pwmCues)
	}
	if len(mockRedis.setBlinkerStates) != 1 || mockRedis.setBlinkerStates[0] != "off" {
		t.Errorf("Expected blinker state 'off' published, got %v", mockRedis.setBlinkerStates)
	}
}

func TestHandleBlinkerRequestLeft(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	defer system.stopBlinker()

	err := system.handleBlinkerRequest("left")
	if err != nil {
		t.Fatalf("handleBlinkerRequest failed: %v", err)
	}
	if system.getBlinkerState() != BlinkerLeft {
		t.Errorf("Expected BlinkerLeft, got %v", system.getBlinkerState())
	}
	if system.blinkerStopChan == nil {
		t.Error("Expected blinker goroutine to be started")
	}
}

func TestHandleBlinkerRequestRight(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	defer system.stopBlinker()

	err := system.handleBlinkerRequest("right")
	if err != nil {
		t.Fatalf("handleBlinkerRequest failed: %v", err)
	}
	if system.getBlinkerState() != BlinkerRight {
		t.Errorf("Expected BlinkerRight, got %v", system.getBlinkerState())
	}
}

func TestHandleBlinkerRequestBoth(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	defer system.stopBlinker()

	err := system.handleBlinkerRequest("both")
	if err != nil {
		t.Fatalf("handleBlinkerRequest failed: %v", err)
	}
	if system.getBlinkerState() != BlinkerBoth {
		t.Errorf("Expected BlinkerBoth, got %v", system.getBlinkerState())
	}
}

func TestHandleBlinkerRequestInvalid(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleBlinkerRequest("invalid")
	if err == nil {
		t.Error("Expected error for invalid blinker state")
	}
}

func TestHandleBlinkerRequestStopsPrevious(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	defer system.stopBlinker()

	_ = system.handleBlinkerRequest("left")
	firstChan := system.blinkerStopChan

	_ = system.handleBlinkerRequest("right")
	if system.blinkerStopChan == firstChan {
		t.Error("Expected new stop channel")
	}
}

// ===== LED Handler Tests =====

func TestHandleLedCueRequest(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	err := system.handleLedCueRequest(5)
	if err != nil {
		t.Fatalf("handleLedCueRequest failed: %v", err)
	}
	if len(mockIO.pwmCues) != 1 || mockIO.pwmCues[0] != 5 {
		t.Errorf("Expected PWM cue 5, got %v", mockIO.pwmCues)
	}
}

func TestHandleLedFadeRequest(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	err := system.handleLedFadeRequest(2, 7)
	if err != nil {
		t.Fatalf("handleLedFadeRequest failed: %v", err)
	}
	if len(mockIO.pwmFades) != 1 || mockIO.pwmFades[0].ch != 2 || mockIO.pwmFades[0].idx != 7 {
		t.Errorf("Expected PWM fade (ch=2, idx=7), got %v", mockIO.pwmFades)
	}
}

// ===== Settings Handler Tests =====

func TestHandleSettingsUpdateBrakeHibernationEnabled(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "enabled"

	err := system.handleSettingsUpdate("scooter.brake-hibernation")
	if err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}

	system.mu.RLock()
	enabled := system.brakeHibernationEnabled
	system.mu.RUnlock()

	if !enabled {
		t.Error("Expected brake hibernation enabled")
	}
}

func TestHandleSettingsUpdateBrakeHibernationDisabled(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	system.brakeHibernationEnabled = true
	mockRedis.hashFieldValue = "disabled"

	err := system.handleSettingsUpdate("scooter.brake-hibernation")
	if err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}

	system.mu.RLock()
	enabled := system.brakeHibernationEnabled
	system.mu.RUnlock()

	if enabled {
		t.Error("Expected brake hibernation disabled")
	}
}

func TestHandleSettingsUpdateAutoStandby(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "300"

	err := system.handleSettingsUpdate("scooter.auto-standby-seconds")
	if err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}

	system.mu.RLock()
	seconds := system.autoStandbySeconds
	system.mu.RUnlock()

	if seconds != 300 {
		t.Errorf("Expected 300 seconds, got %d", seconds)
	}
}

func TestHandleSettingsUpdateAutoStandbyInvalid(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "not-a-number"

	err := system.handleSettingsUpdate("scooter.auto-standby-seconds")
	if err == nil {
		t.Error("Expected error for invalid value")
	}
}

func TestHandleSettingsUpdateUnknown(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleSettingsUpdate("scooter.unknown")
	if err != nil {
		t.Errorf("Unexpected error: %v", err)
	}
}

// ===== Hardware Request Handler Tests =====

func TestHandleHardwareRequestInvalidFormat(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleHardwareRequest("invalid")
	if err == nil {
		t.Error("Expected error for invalid format")
	}
}

func TestHandleHardwareRequestInvalidComponent(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleHardwareRequest("unknown:on")
	if err == nil {
		t.Error("Expected error for invalid component")
	}
}

func TestHandleHardwareRequestDashboardOffDuringUpdate(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	system.dbcUpdating = true

	err := system.handleHardwareRequest("dashboard:off")
	if err == nil {
		t.Error("Expected error when turning off dashboard during DBC update")
	}
}

func TestHandleHardwareRequestDashboardOffForce(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	system.dbcUpdating = true

	err := system.handleHardwareRequest("dashboard:off:force")
	if err != nil {
		t.Fatalf("Force flag should override DBC update check: %v", err)
	}
}

// ===== Update Request Handler Tests =====

func TestHandleUpdateRequestStart(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleUpdateRequest("start")
	if err != nil {
		t.Fatalf("handleUpdateRequest failed: %v", err)
	}
}

func TestHandleUpdateRequestStartDbc(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()

	err := system.handleUpdateRequest("start-dbc")
	if err != nil {
		t.Fatalf("handleUpdateRequest failed: %v", err)
	}

	system.mu.RLock()
	updating := system.dbcUpdating
	system.mu.RUnlock()

	if !updating {
		t.Error("Expected dbcUpdating to be true")
	}
	if !mockRedis.dbcUpdating {
		t.Error("Expected DBC updating persisted to Redis")
	}
}

func TestHandleUpdateRequestCompleteDbc(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	system.dbcUpdating = true
	mockRedis.dbcUpdating = true
	// Force a non-Standby state so the handler doesn't try to drive an
	// FSM transition (the test fixture has no machine initialized).
	system.state = types.StateParked

	err := system.handleUpdateRequest("complete-dbc")
	if err != nil {
		t.Fatalf("handleUpdateRequest failed: %v", err)
	}

	system.mu.RLock()
	updating := system.dbcUpdating
	system.mu.RUnlock()

	if updating {
		t.Error("Expected dbcUpdating to be false")
	}
}

func TestHandleUpdateRequestComplete(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleUpdateRequest("complete")
	if err != nil {
		t.Fatalf("handleUpdateRequest failed: %v", err)
	}
}

func TestHandleUpdateRequestInvalid(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	err := system.handleUpdateRequest("invalid")
	if err == nil {
		t.Error("Expected error for invalid action")
	}
}

// ===== DBC Update Watchdog Tests =====

func TestDbcWatchdogDuration_FallsBackWithoutHeartbeat(t *testing.T) {
	v := &VehicleSystem{}
	// An older DBC image publishes no heartbeat. Cutting its dashboard power
	// at three minutes could interrupt an install, so it keeps the long
	// timeout until it proves it speaks heartbeat.
	if got := v.dbcWatchdogDuration(); got != dbcUpdateWatchdogTimeout {
		t.Errorf("without a heartbeat: %v, want %v", got, dbcUpdateWatchdogTimeout)
	}
}

func TestDbcWatchdogDuration_ShortensOnceHeartbeatSeen(t *testing.T) {
	v := &VehicleSystem{dbcHeartbeatSeen: true}
	if got := v.dbcWatchdogDuration(); got != dbcUpdateHeartbeatTimeout {
		t.Errorf("with a heartbeat: %v, want %v", got, dbcUpdateHeartbeatTimeout)
	}
}

func TestDbcWatchdogTimeouts_AreOrdered(t *testing.T) {
	if dbcUpdateHeartbeatTimeout >= dbcUpdateWatchdogTimeout {
		t.Fatalf("the heartbeat timeout (%v) must be shorter than the fallback (%v)",
			dbcUpdateHeartbeatTimeout, dbcUpdateWatchdogTimeout)
	}
	// Must clear several heartbeat intervals (update-service writes one every
	// 30s) so one lost write is survivable.
	if dbcUpdateHeartbeatTimeout < 3*30*time.Second {
		t.Errorf("heartbeat timeout %v leaves no slack for a missed tick", dbcUpdateHeartbeatTimeout)
	}
}

func TestDbcWatchdogTimeout_YieldsToMapDownload(t *testing.T) {
	// A wedged OTA must not cut the rail a map download is still using.
	if shouldPowerOffAfterWatchdog(types.StateStandby, nil, true) {
		t.Error("must not power off while a map download holds the rail")
	}
	if !shouldPowerOffAfterWatchdog(types.StateStandby, nil, false) {
		t.Error("must power off in standby when nothing else holds the rail")
	}
}

func TestShouldPowerOffAfterWatchdog_NotInStandby(t *testing.T) {
	if shouldPowerOffAfterWatchdog(types.StateParked, nil, false) {
		t.Error("must not power off outside standby")
	}
}

func TestShouldPowerOffAfterWatchdog_DeferredPowerOnSuppressesOff(t *testing.T) {
	on := true
	if shouldPowerOffAfterWatchdog(types.StateStandby, &on, false) {
		t.Error("a deferred power-ON request must not also power off")
	}
}

func TestShouldPowerOffAfterWatchdog_DeferredPowerOffHonoured(t *testing.T) {
	off := false
	if !shouldPowerOffAfterWatchdog(types.StateStandby, &off, false) {
		t.Error("a deferred power-OFF request in standby should power off")
	}
	if shouldPowerOffAfterWatchdog(types.StateStandby, &off, true) {
		t.Error("a map download must still suppress a deferred power-OFF")
	}
}

// ===== Hardware IO Mock Tests =====

func TestHardwareIODigitalOutput(t *testing.T) {
	_, mockIO, _ := newTestVehicleSystem()

	err := mockIO.WriteDigitalOutput("test_pin", true)
	if err != nil {
		t.Fatalf("WriteDigitalOutput failed: %v", err)
	}
	if !mockIO.getDigitalOutput("test_pin") {
		t.Error("Digital output not set")
	}
}

func TestHardwareIOInputCallback(t *testing.T) {
	_, mockIO, _ := newTestVehicleSystem()

	called := false
	var receivedValue bool

	mockIO.RegisterInputCallback("test_input", func(channel string, value bool) error {
		called = true
		receivedValue = value
		return nil
	})

	err := mockIO.SimulateInput("test_input", true)
	if err != nil {
		t.Fatalf("SimulateInput failed: %v", err)
	}
	if !called {
		t.Error("Callback not called")
	}
	if !receivedValue {
		t.Error("Wrong value received")
	}
}

func TestRecordDashboardReadyEventDeduplicatesDeliveredState(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	if !system.recordDashboardReadyEvent(true) {
		t.Fatal("first ready event must be delivered")
	}
	if system.recordDashboardReadyEvent(true) {
		t.Fatal("duplicate ready event must be ignored")
	}
	if !system.recordDashboardReadyEvent(false) {
		t.Fatal("ready-to-not-ready transition must be delivered")
	}
	if system.recordDashboardReadyEvent(false) {
		t.Fatal("duplicate not-ready event must be ignored")
	}

	system.mu.RLock()
	defer system.mu.RUnlock()
	if !system.dashboardReadyEventKnown || system.dashboardReady || system.lastDashboardReadyEvent {
		t.Fatalf("unexpected final dashboard state: known=%v ready=%v last=%v", system.dashboardReadyEventKnown, system.dashboardReady, system.lastDashboardReadyEvent)
	}
}

// ===== State Transition Tests =====
// These tests verify the engine brake behavior during state transitions.
// This was a regression where updateEngineBrake() was called at the end of
// state entry actions, but it read v.state which hadn't been updated yet,
// causing inverted engine brake behavior.

// initTestFSM initializes the FSM for a test system
func initTestFSM(t *testing.T, system *VehicleSystem) {
	t.Helper()
	if err := system.initFSM(context.Background()); err != nil {
		t.Fatalf("Failed to initialize FSM: %v", err)
	}
}

func TestEnterReadyToDrive_EngineBrakeDisabled(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	// Set up initial conditions: kickstand up, no brakes pressed
	mockIO.setDigitalInput("kickstand", false)   // up
	mockIO.setDigitalInput("brake_left", false)  // not pressed
	mockIO.setDigitalInput("brake_right", false) // not pressed
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked (pressed)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)   // closed

	initTestFSM(t, system)

	// Start from Parked state
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Clear any previous outputs
	mockIO.clearDigitalOutputs()

	// Trigger transition to ReadyToDrive via kickstand up event
	supplyDriveStart(t, system)
	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandUp})

	// Allow state transition to complete
	time.Sleep(50 * time.Millisecond)

	// Verify we're in ready-to-drive
	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("Expected state ReadyToDrive, got %v", system.getCurrentState())
	}

	// CRITICAL: engine_brake should be FALSE in ready-to-drive (throttle enabled)
	if mockIO.getDigitalOutput("engine_brake") != false {
		t.Errorf("Engine brake should be FALSE (disabled) in ReadyToDrive with no brakes pressed, got %v",
			mockIO.getDigitalOutput("engine_brake"))
	}
}

func TestEnterReadyToDrive_EngineBrakeFollowsBrakes(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	// Set up initial conditions: kickstand up, LEFT brake pressed
	mockIO.setDigitalInput("kickstand", false)   // up
	mockIO.setDigitalInput("brake_left", true)   // pressed
	mockIO.setDigitalInput("brake_right", false) // not pressed
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	// Start from Parked state
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Clear outputs
	mockIO.clearDigitalOutputs()

	// Trigger transition to ReadyToDrive
	supplyDriveStart(t, system)
	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandUp})
	time.Sleep(50 * time.Millisecond)

	// engine_brake should be TRUE when brake lever is pressed
	if mockIO.getDigitalOutput("engine_brake") != true {
		t.Errorf("Engine brake should be TRUE when brake lever is pressed in ReadyToDrive, got %v",
			mockIO.getDigitalOutput("engine_brake"))
	}
}

func TestEnterParked_EngineBrakeEnabled(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	// Set up initial conditions: start with kickstand up, then will put it down
	mockIO.setDigitalInput("kickstand", false)   // up (will change to down)
	mockIO.setDigitalInput("brake_left", false)  // not pressed
	mockIO.setDigitalInput("brake_right", false) // not pressed
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	// Start from ReadyToDrive state
	if err := system.machine.SetState(fsm.StateReadyToDrive); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true
	system.readyToDriveEntryTime = time.Now().Add(-2 * time.Second) // bypass debounce

	// Clear outputs
	mockIO.clearDigitalOutputs()

	// Simulate kickstand going down
	mockIO.setDigitalInput("kickstand", true) // down

	// Trigger transition to Parked
	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandDown})
	time.Sleep(50 * time.Millisecond)

	// Verify we're in parked
	if system.getCurrentState() != types.StateParked {
		t.Errorf("Expected state Parked, got %v", system.getCurrentState())
	}

	// CRITICAL: engine_brake should be TRUE in parked (throttle disabled)
	if mockIO.getDigitalOutput("engine_brake") != true {
		t.Errorf("Engine brake should be TRUE (enabled) in Parked state, got %v",
			mockIO.getDigitalOutput("engine_brake"))
	}
}

func TestParkedToReadyToDrive_EngineBrakeTransition(t *testing.T) {
	// This test verifies the full transition cycle that was broken before the fix.
	// The bug caused engine_brake to be inverted after transitions.
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true) // down (parked)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	// Start from Parked
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Clear and verify engine_brake is TRUE in parked by re-entering
	mockIO.clearDigitalOutputs()
	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("Failed to set state to Standby: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	system.dashboardReady = true // Restore after standby clears it
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set state to Parked: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if mockIO.getDigitalOutput("engine_brake") != true {
		t.Errorf("Step 1: Engine brake should be TRUE in Parked, got %v", mockIO.getDigitalOutput("engine_brake"))
	}

	// Now transition to ReadyToDrive
	mockIO.setDigitalInput("kickstand", false) // up
	mockIO.clearDigitalOutputs()
	system.dashboardReady = true // Ensure dashboard ready for guard
	supplyDriveStart(t, system)

	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandUp})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateReadyToDrive {
		t.Fatalf("Expected ReadyToDrive, got %v", system.getCurrentState())
	}

	// CRITICAL CHECK: This was the bug - engine_brake ended up TRUE instead of FALSE
	if mockIO.getDigitalOutput("engine_brake") != false {
		t.Errorf("Step 2: Engine brake should be FALSE in ReadyToDrive (no brakes pressed), got %v",
			mockIO.getDigitalOutput("engine_brake"))
	}

	// Now go back to Parked
	mockIO.setDigitalInput("kickstand", true) // down
	system.readyToDriveEntryTime = time.Now().Add(-2 * time.Second)
	mockIO.clearDigitalOutputs()

	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandDown})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateParked {
		t.Fatalf("Expected Parked, got %v", system.getCurrentState())
	}

	// CRITICAL CHECK: This was the bug - engine_brake ended up FALSE instead of TRUE
	if mockIO.getDigitalOutput("engine_brake") != true {
		t.Errorf("Step 3: Engine brake should be TRUE in Parked, got %v",
			mockIO.getDigitalOutput("engine_brake"))
	}
}

func TestEnterStandby_FromShuttingDown(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	// Start from ShuttingDown
	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true

	mockIO.clearDigitalOutputs()

	// Transition to Standby (via timeout event)
	system.machine.Send(librefsm.Event{ID: fsm.EvShutdownTimeout})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateStandby {
		t.Errorf("Expected Standby, got %v", system.getCurrentState())
	}
}

func TestKickstandDown_DeferredDuringDebounce(t *testing.T) {
	// When kickstand goes down within the debounce window after entering
	// ready-to-drive, the event should be deferred (not dropped). After the
	// debounce window expires, the GPIO state is re-read and if the kickstand
	// is still down the transition to Parked should fire.
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", false) // up
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Transition to ReadyToDrive via kickstand up
	supplyDriveStart(t, system)
	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandUp})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateReadyToDrive {
		t.Fatalf("Expected ReadyToDrive, got %v", system.getCurrentState())
	}

	// Immediately put kickstand down (within debounce window)
	mockIO.setDigitalInput("kickstand", true) // down
	if err := system.handleInputChange("kickstand", true); err != nil {
		t.Fatalf("handleInputChange failed: %v", err)
	}

	// Should still be in ReadyToDrive (debounce deferred the event)
	time.Sleep(50 * time.Millisecond)
	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("Expected ReadyToDrive during debounce, got %v", system.getCurrentState())
	}

	// Wait for debounce window to expire (parkDebounceTime = 1s)
	time.Sleep(1100 * time.Millisecond)

	// Now should have transitioned to Parked via the deferred event
	if system.getCurrentState() != types.StateParked {
		t.Errorf("Expected Parked after deferred kickstand-down, got %v", system.getCurrentState())
	}
}

func TestKickstandDown_DeferredCancelledByKickstandUp(t *testing.T) {
	// When kickstand goes down within the debounce window but is then
	// lifted back up before the window expires, the deferred event should
	// be cancelled (GPIO re-read shows kickstand is up).
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", false) // up
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Transition to ReadyToDrive
	supplyDriveStart(t, system)
	system.machine.Send(librefsm.Event{ID: fsm.EvKickstandUp})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateReadyToDrive {
		t.Fatalf("Expected ReadyToDrive, got %v", system.getCurrentState())
	}

	// Kickstand down within debounce window
	mockIO.setDigitalInput("kickstand", true)
	if err := system.handleInputChange("kickstand", true); err != nil {
		t.Fatalf("handleInputChange (down) failed: %v", err)
	}

	// Kickstand back up before debounce expires — this cancels the deferred timer
	// and sends EvKickstandUp immediately (no-op since already in RTD)
	mockIO.setDigitalInput("kickstand", false)
	if err := system.handleInputChange("kickstand", false); err != nil {
		t.Fatalf("handleInputChange (up) failed: %v", err)
	}

	// Wait for the original debounce window to pass
	time.Sleep(1200 * time.Millisecond)

	// Should still be in ReadyToDrive — the deferred event was cancelled
	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("Expected ReadyToDrive (deferred cancelled), got %v", system.getCurrentState())
	}
}

func TestEnterShuttingDown_EnginePowerOff(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	// Start from Parked
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true

	// Set engine power on initially
	mockIO.setDigitalOutput("engine_power", true)

	// Trigger shutdown via lock event
	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("Expected ShuttingDown, got %v", system.getCurrentState())
	}

	// Engine power should be turned off during shutdown
	if mockIO.getDigitalOutput("engine_power") != false {
		t.Errorf("Engine power should be FALSE during shutdown, got %v",
			mockIO.getDigitalOutput("engine_power"))
	}
}

// ===== 48v_detect / main-power publish =====

func TestHandleInputChange_48vDetect_PublishesMainPower(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("Failed to set initial state: %v", err)
	}
	system.initialized = true

	if err := system.handleInputChange("48v_detect", true); err != nil {
		t.Fatalf("handleInputChange(48v_detect, true): %v", err)
	}
	if err := system.handleInputChange("48v_detect", false); err != nil {
		t.Fatalf("handleInputChange(48v_detect, false): %v", err)
	}

	if got, want := mockRedis.mainPowerSets, []bool{true, false}; len(got) != len(want) {
		t.Fatalf("mainPowerSets = %v, want %v", got, want)
	}
	for i, v := range []bool{true, false} {
		if mockRedis.mainPowerSets[i] != v {
			t.Errorf("mainPowerSets[%d] = %v, want %v", i, mockRedis.mainPowerSets[i], v)
		}
	}
}

// ===== Shutdown abort / deferred unlock tests =====

func countPublishedMessages(mock *mockMessagingClient, channel, message string) int {
	n := 0
	for _, m := range mock.publishedMessages {
		if m.channel == channel && m.message == message {
			n++
		}
	}
	return n
}

// Plain lock sets dbcPoweroffSent; the unlock handler then defers the unlock
// instead of transitioning back to Parked.
func TestUnlockDuringShutdown_PoweroffSent_Defers(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// Transition into ShuttingDown via lock.
	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateShuttingDown {
		t.Fatalf("expected ShuttingDown, got %v", system.getCurrentState())
	}
	if !system.dbcPoweroffSent.Load() {
		t.Fatalf("expected dbcPoweroffSent=true after normal lock, got false")
	}
	if countPublishedMessages(mockRedis, "dbc:command", "poweroff") != 1 {
		t.Fatalf("expected exactly one dbc:command poweroff, got %d",
			countPublishedMessages(mockRedis, "dbc:command", "poweroff"))
	}

	// User sends unlock during the 5s window. Handler should defer.
	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("handleStateRequest unlock: %v", err)
	}
	if !system.pendingUnlock.Load() {
		t.Fatalf("expected pendingUnlock=true after deferred unlock, got false")
	}
	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("FSM should stay in ShuttingDown after deferred unlock, got %v",
			system.getCurrentState())
	}
}

// Update-in-progress lock skips the poweroff publish; unlock during shutdown
// should transition straight back to Parked without queuing.
func TestUnlockDuringShutdown_DbcUpdating_AbortsCleanly(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// Simulate an active DBC update so EnterShuttingDown skips the poweroff.
	system.mu.Lock()
	system.dbcUpdating = true
	system.mu.Unlock()

	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateShuttingDown {
		t.Fatalf("expected ShuttingDown, got %v", system.getCurrentState())
	}
	if system.dbcPoweroffSent.Load() {
		t.Fatalf("expected dbcPoweroffSent=false with update in progress, got true")
	}
	if countPublishedMessages(mockRedis, "dbc:command", "poweroff") != 0 {
		t.Fatalf("expected zero dbc:command poweroff with update in progress, got %d",
			countPublishedMessages(mockRedis, "dbc:command", "poweroff"))
	}

	// Unlock during shutdown aborts back to Parked immediately.
	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("handleStateRequest unlock: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateParked {
		t.Errorf("expected Parked after safe abort, got %v", system.getCurrentState())
	}
	if system.pendingUnlock.Load() {
		t.Errorf("pendingUnlock should be false on safe abort, got true")
	}
}

// Going all the way through to Standby clears dbcPoweroffSent and — when no
// deferred unlock is queued — does not auto-send EvUnlock.
func TestShutdownToStandby_ClearsFlag_NoAutoUnlock(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)
	if !system.dbcPoweroffSent.Load() {
		t.Fatalf("expected dbcPoweroffSent=true after lock")
	}

	// Drive the shutdown timeout manually.
	system.machine.Send(librefsm.Event{ID: fsm.EvShutdownTimeout})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateStandby {
		t.Fatalf("expected Standby, got %v", system.getCurrentState())
	}
	if system.dbcPoweroffSent.Load() {
		t.Errorf("EnterStandby should clear dbcPoweroffSent")
	}
	if system.pendingUnlock.Load() {
		t.Errorf("pendingUnlock should be false when no unlock was queued")
	}
}

// Unlock during a committed shutdown is queued, shutdown timer fires to
// Standby, EnterStandby replays the EvUnlock, and we end up in Parked.
func TestDeferredUnlock_ReplayedFromStandby(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Lock -> ShuttingDown -> poweroff sent.
	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)
	if !system.dbcPoweroffSent.Load() {
		t.Fatalf("setup: expected dbcPoweroffSent=true")
	}

	// Unlock is queued, not forwarded.
	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("handleStateRequest unlock: %v", err)
	}
	if !system.pendingUnlock.Load() {
		t.Fatalf("unlock should have been queued")
	}

	// Shutdown timer fires; we reach Standby and the queued unlock replays.
	system.machine.Send(librefsm.Event{ID: fsm.EvShutdownTimeout})
	// EnterStandby runs synchronously, but the replay is a goroutine that
	// hits the machine's event channel. Give it time to be processed.
	time.Sleep(100 * time.Millisecond)

	if system.pendingUnlock.Load() {
		t.Errorf("pendingUnlock should be cleared after replay")
	}
	if system.getCurrentState() != types.StateParked {
		t.Errorf("expected Parked after replayed unlock, got %v", system.getCurrentState())
	}
}

// Re-entering ShuttingDown (a second lock during a queued-unlock window)
// drops the queued unlock — user's most recent intent wins.
func TestReEnterShuttingDown_ClearsPendingUnlock(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true
	system.pendingUnlock.Store(true) // pretend an unlock was queued

	// Re-enter ShuttingDown (e.g., through a lock command that loops us via
	// a timeout path). Directly re-run EnterShuttingDown by setting state.
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("SetState ShuttingDown: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	if system.pendingUnlock.Load() {
		t.Errorf("EnterShuttingDown should clear pendingUnlock; got true")
	}
}

// EnterParked from ShuttingDown (safe abort path) replays cue 1 or 2 to
// bring the lights back on.
func TestEnterParked_FromShuttingDown_ReplaysLightsCue(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// Clear recorded cues accumulated from EnterShuttingDown so we can
	// assert cleanly on what EnterParked emits.
	mockIO.pwmCues = nil

	// The abort path only exists while the DBC has not been told to halt, which
	// is what CanAbortShutdown guards. EnterShuttingDown published the poweroff
	// above, so put the tracker back where an abortable shutdown leaves it: a
	// DBC update in progress, or a publish that did not go out.
	system.dbcPoweroffSent.Store(false)

	// Abort path: EvUnlock during ShuttingDown goes back to Parked.
	system.machine.Send(librefsm.Event{ID: fsm.EvUnlock})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateParked {
		t.Fatalf("expected Parked, got %v", system.getCurrentState())
	}

	// Brakes off -> cue 1 should be played.
	found := false
	for _, idx := range mockIO.pwmCues {
		if idx == 1 {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected cue 1 (lights-on) to be played on abort, got cues=%v",
			mockIO.pwmCues)
	}
}

// ===== Regression tests for inpin's bug =====
// See bean librescoot-olm0: "no lights, no DBC in parked state, handlebar
// locked" after a lock+unlock sequence via Sunshine/radio-gaga. The root
// cause was the ShuttingDown -> Parked abort path running with a DBC that
// had already been told to halt.

// Exact reproduction of the reported sequence: Parked -> Lock -> Unlock.
// Before the fix, this would land in Parked with dbcPoweroffSent stale
// and no lights-on cue played. After the fix, the unlock is queued and
// replayed from Standby, yielding a clean Parked with cue 1 played.
func TestRegression_LockThenUnlockDuringShutdown_EndsInParkedWithLights(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	// Step 1: user sends lock via Sunshine. Vehicle enters ShuttingDown,
	// DBC is told to halt.
	if err := system.handleStateRequest("lock"); err != nil {
		t.Fatalf("handleStateRequest(lock): %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if system.getCurrentState() != types.StateShuttingDown {
		t.Fatalf("after lock, expected ShuttingDown got %v", system.getCurrentState())
	}
	if !system.dbcPoweroffSent.Load() {
		t.Fatalf("after lock, expected dbcPoweroffSent=true")
	}

	// Step 2: user sends unlock via Sunshine, ~2s into the shutdown window.
	// The handler must NOT let the FSM abort back to Parked (DBC is halting).
	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("handleStateRequest(unlock): %v", err)
	}
	if !system.pendingUnlock.Load() {
		t.Fatalf("unlock during committed shutdown must be queued, not forwarded")
	}
	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("after queued unlock, must stay in ShuttingDown, got %v",
			system.getCurrentState())
	}

	// Step 3: shutdown timer fires, we land in Standby, GPIO is cut.
	system.machine.Send(librefsm.Event{ID: fsm.EvShutdownTimeout})
	// Give enough time for EnterStandby to run + the goroutine-dispatched
	// EvUnlock replay to hit the event loop and transition back to Parked.
	time.Sleep(150 * time.Millisecond)

	// Final state: back in Parked with the queued unlock satisfied.
	if system.getCurrentState() != types.StateParked {
		t.Errorf("after replay, expected Parked got %v", system.getCurrentState())
	}
	if system.pendingUnlock.Load() {
		t.Errorf("pendingUnlock must be cleared after replay")
	}
	if system.dbcPoweroffSent.Load() {
		t.Errorf("dbcPoweroffSent must be cleared at Standby entry")
	}

	// Lights must have been turned back on via cue 1 or 2 somewhere in
	// the final EnterParked. (EnterShuttingDown played cue 7/8 off,
	// EnterParked-from-Standby plays cue 1/2 on.)
	lightsOnCue := false
	for _, c := range mockIO.pwmCues {
		if c == 1 || c == 2 {
			lightsOnCue = true
			break
		}
	}
	if !lightsOnCue {
		t.Errorf("expected cue 1 or 2 to be played (lights back on), got cues=%v",
			mockIO.pwmCues)
	}

	// The poweroff publish must have gone out exactly once across the
	// whole sequence — we committed at EnterShuttingDown and didn't
	// duplicate it on the replay path.
	if n := countPublishedMessages(mockRedis, "dbc:command", "poweroff"); n != 1 {
		t.Errorf("expected exactly 1 dbc:command poweroff, got %d", n)
	}
}

// Multiple unlocks during the same shutdown window must queue idempotently —
// EnterStandby replays a single EvUnlock, not a burst.
func TestRegression_MultipleUnlocksDuringShutdown_QueueIdempotently(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	// Send unlock three times in a row — all should funnel into pendingUnlock,
	// which is a single-bit latch.
	for i := 0; i < 3; i++ {
		if err := system.handleStateRequest("unlock"); err != nil {
			t.Fatalf("unlock %d: %v", i, err)
		}
	}
	if !system.pendingUnlock.Load() {
		t.Fatalf("pendingUnlock must be true after repeated deferrals")
	}

	// After replay, pendingUnlock is cleared exactly once — the CAS
	// semantics ensure no "spare" queued unlock lingers.
	system.machine.Send(librefsm.Event{ID: fsm.EvShutdownTimeout})
	time.Sleep(150 * time.Millisecond)

	if system.pendingUnlock.Load() {
		t.Errorf("pendingUnlock must be cleared by CAS on replay")
	}
	if system.getCurrentState() != types.StateParked {
		t.Errorf("expected Parked after replay, got %v", system.getCurrentState())
	}
}

// Lock -> queued unlock -> second lock overrides the queue. The user's most
// recent intent wins and we shouldn't wake back up after the second lock.
func TestRegression_SecondLockClearsQueuedUnlock(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// First lock.
	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	// Queue an unlock.
	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if !system.pendingUnlock.Load() {
		t.Fatalf("setup: expected pendingUnlock=true")
	}

	// Timeout back to Parked (via EvShutdownTimeout -> Standby -> replayed
	// EvUnlock -> Parked). Then the user locks again before timer fires.
	// Simpler repro: re-enter ShuttingDown directly, verifying that fresh
	// entry clears the queue.
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("SetState ShuttingDown: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	if system.pendingUnlock.Load() {
		t.Errorf("second lock intent must clear queued unlock")
	}
}

// An unlock arriving while the vehicle is in Parked (not ShuttingDown)
// must not be queued — it should forward normally. Guards against the
// handler accidentally broadening the queue condition.
func TestRegression_UnlockInParkedIsNotQueued(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// Poisoning: pretend poweroff was sent (shouldn't matter — we're in
	// Parked, not ShuttingDown).
	system.dbcPoweroffSent.Store(true)

	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if system.pendingUnlock.Load() {
		t.Errorf("unlock in Parked must not be queued")
	}
}

// An unlock arriving in Standby is forwarded as a normal wake — not queued —
// unless a DBC halt started from standby is still in its window (see
// TestUnlockDuringStandbyHaltIsReplayedAfterThePowerCut).
func TestRegression_UnlockInStandbyIsNotQueued(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// No halt in progress: the flag is clear in Standby.
	system.dbcPoweroffSent.Store(false)

	if err := system.handleStateRequest("unlock"); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if system.pendingUnlock.Load() {
		t.Errorf("unlock in Standby must not be queued")
	}
	time.Sleep(50 * time.Millisecond)
	if system.getCurrentState() != types.StateParked {
		t.Errorf("unlock from Standby should transition to Parked, got %v",
			system.getCurrentState())
	}
}

// ===== Hop-on / hop-off mode tests =====

// Parked -> HopOn -> Parked must NOT re-arm the auto-standby timer: the
// timer is owned by StateAtRest, and sibling transitions inside the group
// don't fire OnEnter on the parent. The captured deadline should survive
// the detour intact.
func TestHopOn_AutoStandbyDeadlinePreserved(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)
	system.autoStandbySeconds = 900 // mirror the production default

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	system.initialized = true

	system.mu.RLock()
	deadlineBefore := system.autoStandbyDeadline
	system.mu.RUnlock()
	if deadlineBefore.IsZero() {
		t.Fatal("auto-standby deadline should be armed after entering Parked")
	}

	if err := system.handleHopOnRequest("engage"); err != nil {
		t.Fatalf("hop-on engage: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if system.machine.CurrentState() != fsm.StateHopOn {
		t.Fatalf("expected StateHopOn, got %v", system.machine.CurrentState())
	}

	if err := system.handleHopOnRequest("release"); err != nil {
		t.Fatalf("hop-on release: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if system.machine.CurrentState() != fsm.StateParked {
		t.Fatalf("expected StateParked after release, got %v", system.machine.CurrentState())
	}

	system.mu.RLock()
	deadlineAfter := system.autoStandbyDeadline
	system.mu.RUnlock()
	if !deadlineAfter.Equal(deadlineBefore) {
		t.Errorf("auto-standby deadline changed across hop-on detour: before=%v after=%v",
			deadlineBefore, deadlineAfter)
	}
}

// Sending kickstand events while in StateHopOn must not transition.
// BlockedEvents on the state declaratively pre-empts the FSM event.
func TestHopOn_KickstandEventsBlocked(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateHopOn); err != nil {
		t.Fatalf("SetState HopOn: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvKickstandUp}); err != nil {
		t.Fatalf("send kickstand-up: %v", err)
	}
	if system.machine.CurrentState() != fsm.StateHopOn {
		t.Errorf("kickstand-up must not transition out of HopOn; got %v", system.machine.CurrentState())
	}

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvKickstandDown}); err != nil {
		t.Fatalf("send kickstand-down: %v", err)
	}
	if system.machine.CurrentState() != fsm.StateHopOn {
		t.Errorf("kickstand-down must not transition out of HopOn; got %v", system.machine.CurrentState())
	}
}

// Lock command from HopOn fires the parent StateAtRest transition to
// ShuttingDown (with seatbox-closed guard satisfied).
func TestHopOn_LockTransitionsToShuttingDown(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true) // closed -> guard passes

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateHopOn); err != nil {
		t.Fatalf("SetState HopOn: %v", err)
	}
	system.initialized = true

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvLock}); err != nil {
		t.Fatalf("send lock: %v", err)
	}
	if system.machine.CurrentState() != fsm.StateShuttingDown {
		t.Errorf("lock from HopOn should reach ShuttingDown; got %v", system.machine.CurrentState())
	}
}

// Keycard tap in StateHopOn unlocks to Parked (child-state override) rather
// than inheriting StateAtRest's "tap to lock" behavior. A rider returning to
// a hop-on'd scooter expects the keycard to release it, mirroring the
// mobile-app unlock path.
func TestHopOn_KeycardAuthUnlocksToParked(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateHopOn); err != nil {
		t.Fatalf("SetState HopOn: %v", err)
	}
	system.initialized = true

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvKeycardAuth}); err != nil {
		t.Fatalf("send keycard-auth: %v", err)
	}
	if system.machine.CurrentState() != fsm.StateParked {
		t.Errorf("keycard tap in HopOn should unlock to Parked; got %v", system.machine.CurrentState())
	}
}

// Keycard tap in StateHopOnLearning is intentionally NOT overridden — it
// still inherits the parent StateAtRest transition and locks to
// ShuttingDown. Learning mode is a brief setup flow; only HopOn proper gets
// the rider-friendly unlock-on-tap behavior.
func TestHopOnLearning_KeycardAuthLocksToShuttingDown(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateHopOnLearning); err != nil {
		t.Fatalf("SetState HopOnLearning: %v", err)
	}
	system.initialized = true

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvKeycardAuth}); err != nil {
		t.Fatalf("send keycard-auth: %v", err)
	}
	if system.machine.CurrentState() != fsm.StateShuttingDown {
		t.Errorf("keycard tap in HopOnLearning should lock to ShuttingDown; got %v", system.machine.CurrentState())
	}
}

// HopOnLearning enters without user-facing side-effects: no LED cue, no
// backlight toggle. The dashboard renders its own learn overlay.
func TestHopOnLearning_NoSideEffects(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	system.initialized = true

	mockIO.pwmCues = nil // clear cues from EnterParked

	if err := system.handleHopOnRequest("engage-learning"); err != nil {
		t.Fatalf("engage-learning: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if system.machine.CurrentState() != fsm.StateHopOnLearning {
		t.Fatalf("expected StateHopOnLearning, got %v", system.machine.CurrentState())
	}
	if len(mockIO.pwmCues) != 0 {
		t.Errorf("learning entry should be silent; got pwmCues=%v", mockIO.pwmCues)
	}
}

// Saved state "hop-on" in Redis at startup must land the FSM directly in
// StateHopOn. The previous flag-based heuristic is gone; the leaf state
// itself is authoritative across crashes.
func TestHopOn_RestoreFromSavedState(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.vehicleState = types.StateHopOn
	system.autoStandbySeconds = 900 // mirror the production default

	initTestFSM(t, system)

	system.restoreFSMState(types.StateHopOn)

	if system.machine.CurrentState() != fsm.StateHopOn {
		t.Errorf("expected StateHopOn after restore, got %v", system.machine.CurrentState())
	}
	// Parent OnEnter must have armed the auto-standby timer too — the
	// hierarchical SetState fix guarantees this.
	system.mu.RLock()
	deadline := system.autoStandbyDeadline
	system.mu.RUnlock()
	if deadline.IsZero() {
		t.Errorf("auto-standby timer should be armed after restoring into the at-rest group")
	}
}

// ===== Output Fault Tests =====

// A tracked output that cannot be written raises its channel's code, and the
// machine still ends up where the transition sent it. The entry action is a
// side effect; only a guard can stop a transition.
func TestWriteOutput_EnginePowerFailureRaisesFault(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.failOutput("engine_power", fmt.Errorf("gpio line busy"))

	// The SetState error is deliberately ignored: whether the entry action
	// reported one is not what callers act on, the fault is the record.
	_ = system.machine.SetState(fsm.StateParked)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked despite the failed write, got %v", got)
	}
	if !faultActive(mockRedis, FaultEnginePowerOutput) {
		t.Error("expected the engine power output fault to be raised")
	}
	if desc := faultDescription(mockRedis, FaultEnginePowerOutput); desc != "engine_power output write failed: gpio line busy" {
		t.Errorf("unexpected fault description: %q", desc)
	}
}

// The fault clears on the next successful write to the same channel, which is
// why the code is keyed on the channel and not on the call site.
func TestWriteOutput_EnginePowerFaultClearsOnNextWrite(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.failOutput("engine_power", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)
	if !faultActive(mockRedis, FaultEnginePowerOutput) {
		t.Fatal("expected the engine power output fault to be raised")
	}

	mockIO.failOutput("engine_power", nil)
	_ = system.machine.SetState(fsm.StateStandby)
	_ = system.machine.SetState(fsm.StateParked)

	if faultActive(mockRedis, FaultEnginePowerOutput) {
		t.Error("expected the engine power output fault to clear on the next successful write")
	}
}

func TestWriteOutput_DashboardPowerFailureRaisesFault(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalInput("kickstand", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	system.dashboardReady = true
	mockIO.failOutput("dashboard_power", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateReadyToDrive)

	if !faultActive(mockRedis, FaultDashboardPowerOutput) {
		t.Error("expected the dashboard power output fault to be raised")
	}
}

// Cutting dashboard power kills update-service on the DBC mid-transfer before
// its deferred cleanup runs, orphaning the "download-transfer:dbc" suspend
// inhibitor in this board's Redis. setPower is the single choke point for
// every dashboard power-off, so it must release that inhibitor itself.
func TestSetPower_DashboardOff_RemovesOrphanedDbcDownloadInhibitor(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()

	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	found := false
	for _, id := range mockRedis.removedInhibitors {
		if id == "download-transfer:dbc" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected download-transfer:dbc inhibitor to be removed, got %v", mockRedis.removedInhibitors)
	}
}

// Powering the dashboard on must not touch the inhibitor: only the power-off
// path is where the orphan can occur.
func TestSetPower_DashboardOn_DoesNotRemoveDbcDownloadInhibitor(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()

	if err := system.setPower("dashboard_power", true); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	for _, id := range mockRedis.removedInhibitors {
		if id == "download-transfer:dbc" {
			t.Errorf("did not expect download-transfer:dbc inhibitor removal on power-on, got %v", mockRedis.removedInhibitors)
		}
	}
}

// The link transport recorded at DBC power-off is what lsc doctor reports when
// the installer has taken the DBC's place on the USB port and the live routing
// table no longer describes normal operation.
func TestSetPower_DashboardOff_RecordsDbcLink(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.dbcLinks = hardware.DbcLinks{Active: "usb0", USB: true, PPP: true}
	mockRedis.dashboardPower = true

	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	if len(mockRedis.dbcLinkSets) != 1 || mockRedis.dbcLinkSets[0] != "usb0" {
		t.Fatalf("recorded links = %v, want [usb0]", mockRedis.dbcLinkSets)
	}
	if len(mockRedis.dbcUSBSets) != 1 || !mockRedis.dbcUSBSets[0] || !mockRedis.dbcPPPSets[0] {
		t.Fatalf("recorded link health = usb %v ppp %v, want both up", mockRedis.dbcUSBSets, mockRedis.dbcPPPSets)
	}
}

// No route at power-off is recorded as "none", which is distinct from no record
// at all: doctor must tell "the DBC was unreachable" from "never sampled".
func TestSetPower_DashboardOff_RecordsNoRouteAsNone(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.dashboardPower = true

	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	if len(mockRedis.dbcLinkSets) != 1 || mockRedis.dbcLinkSets[0] != "none" {
		t.Fatalf("recorded links = %v, want [none]", mockRedis.dbcLinkSets)
	}
	if mockRedis.dbcUSBSets[0] || mockRedis.dbcPPPSets[0] {
		t.Fatalf("recorded link health = usb %v ppp %v, want both down", mockRedis.dbcUSBSets, mockRedis.dbcPPPSets)
	}
}

func TestSetPower_DashboardOn_DoesNotRecordDbcLink(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.dbcLinks = hardware.DbcLinks{Active: "usb0", USB: true}

	if err := system.setPower("dashboard_power", true); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	if len(mockRedis.dbcLinkSets) != 0 {
		t.Fatalf("recorded links = %v, want none on power-on", mockRedis.dbcLinkSets)
	}
}

// A second power-off on an already unpowered DBC samples a torn-down link, so it
// must not overwrite the record from the session that actually ended.
func TestSetPower_DashboardOffTwice_KeepsFirstRecord(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.dbcLinks = hardware.DbcLinks{Active: "usb0", USB: true, PPP: true}
	mockRedis.dashboardPower = true

	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}
	// The real client persists dashboard:power in finishPowerOutput; the mock's
	// GetDashboardPower reflects whatever was last set.
	mockIO.dbcLinks = hardware.DbcLinks{}
	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	if len(mockRedis.dbcLinkSets) != 1 || mockRedis.dbcLinkSets[0] != "usb0" {
		t.Fatalf("recorded links = %v, want only the first [usb0]", mockRedis.dbcLinkSets)
	}
}

func TestSetPower_DashboardOff_LinkReadFailureRecordsNothing(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.dbcLinkErr = fmt.Errorf("read /proc/net/route: no such file")
	mockRedis.dashboardPower = true

	if err := system.setPower("dashboard_power", false); err != nil {
		t.Fatalf("setPower: %v", err)
	}

	if len(mockRedis.dbcLinkSets) != 0 {
		t.Fatalf("recorded links = %v, want nothing when the route is unreadable", mockRedis.dbcLinkSets)
	}
}

func TestWriteOutput_EngineBrakeFailureRaisesFault(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)

	if !faultActive(mockRedis, FaultEngineBrakeOutput) {
		t.Error("expected the engine brake output fault to be raised")
	}
}

// engine_brake is rewritten on every brake lever edge, so its fault is close to
// self-clearing in practice.
func TestWriteOutput_EngineBrakeFaultClearsOnBrakeEdge(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	system.initialized = true
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)
	if !faultActive(mockRedis, FaultEngineBrakeOutput) {
		t.Fatal("expected the engine brake output fault to be raised")
	}

	mockIO.failOutput("engine_brake", nil)
	if err := system.handleInputChange("brake_left", true); err != nil {
		t.Fatalf("brake edge: %v", err)
	}

	if faultActive(mockRedis, FaultEngineBrakeOutput) {
		t.Error("expected the engine brake output fault to clear on the next lever edge")
	}
}

// The failed brake write and the dark ECU it causes are separate faults with
// separate lifetimes. The write is retried on every lever edge; the controller
// stays unpowered until something enters a state that powers it, so the lever
// edge that clears code 5 must not take the standing fault with it.
func TestEnterParked_BrakeFailureRaisesEcuHeldUnpowered(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	system.initialized = true
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)

	if !faultActive(mockRedis, FaultEcuHeldUnpowered) {
		t.Fatal("expected the held-unpowered fault to be raised")
	}
	if mockIO.getDigitalOutput("engine_power") {
		t.Fatal("expected the interlock to leave engine power cut")
	}

	mockIO.failOutput("engine_brake", nil)
	if err := system.handleInputChange("brake_left", true); err != nil {
		t.Fatalf("brake edge: %v", err)
	}

	if faultActive(mockRedis, FaultEngineBrakeOutput) {
		t.Error("expected the brake output fault to clear on the lever edge")
	}
	if mockIO.getDigitalOutput("engine_power") {
		t.Error("nothing on the lever edge path repowers the ECU")
	}
	if !faultActive(mockRedis, FaultEcuHeldUnpowered) {
		t.Error("the held-unpowered fault must stand while the ECU is still dark")
	}
}

// The one condition that resolves it: engine power actually back on.
func TestEnterParked_EcuHeldUnpoweredClearsOnRepower(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	system.initialized = true
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)
	if !faultActive(mockRedis, FaultEcuHeldUnpowered) {
		t.Fatal("expected the held-unpowered fault to be raised")
	}

	mockIO.failOutput("engine_brake", nil)
	_ = system.machine.SetState(fsm.StateStandby)
	_ = system.machine.SetState(fsm.StateParked)

	if !mockIO.getDigitalOutput("engine_power") {
		t.Fatal("expected the ECU to be powered once the brake write succeeds")
	}
	if faultActive(mockRedis, FaultEcuHeldUnpowered) {
		t.Error("the held-unpowered fault must clear once the ECU is powered")
	}
}

// Channels outside the map are not fault reported: a stuck horn is not
// something a rider or a mechanic acts on through the fault view.
func TestWriteOutput_UntrackedChannelReportsNothing(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.failOutput("horn", fmt.Errorf("gpio line busy"))

	if err := system.writeOutput("horn", true); err == nil {
		t.Error("expected the write error to be returned unchanged")
	}

	mockRedis.mu.Lock()
	calls := len(mockRedis.faultCalls)
	mockRedis.mu.Unlock()
	if calls != 0 {
		t.Errorf("expected no fault traffic for an untracked channel, got %d calls", calls)
	}
}

// The startup reconcile clears every code this service owns.
func TestClearOwnedFaults(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()

	system.clearOwnedFaults()

	for _, code := range ownedFaultCodes {
		if faultActive(mockRedis, code) {
			t.Errorf("fault %d should not be active after the startup reconcile", code)
		}
	}
	mockRedis.mu.Lock()
	calls := len(mockRedis.faultCalls)
	mockRedis.mu.Unlock()
	if calls != len(ownedFaultCodes) {
		t.Errorf("expected one clear per owned code, got %d calls for %d codes", calls, len(ownedFaultCodes))
	}
}

// ===== Entry Action Semantics Tests =====

// The interlock, and the single most important assertion in the suite: without
// a confirmed engine brake, the ECU must not come up.
func TestEnterParked_BrakeFailureLeavesEnginePowerLow(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalOutput("engine_power", true)
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)

	if mockIO.getDigitalOutput("engine_power") {
		t.Error("a failed engine brake write must leave engine power low")
	}
	if !faultActive(mockRedis, FaultEngineBrakeOutput) {
		t.Error("expected the engine brake output fault to be raised")
	}
	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked, got %v", got)
	}
}

// A dark dashboard is not a reason to skip the interlock and the ECU power-up.
func TestEnterParked_DashboardFailureStillRunsInterlock(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.failOutput("dashboard_power", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)

	if !mockIO.getDigitalOutput("engine_brake") {
		t.Error("the engine brake must still be engaged after a failed dashboard write")
	}
	if !mockIO.getDigitalOutput("engine_power") {
		t.Error("the ECU must still be powered after a failed dashboard write")
	}
	if !faultActive(mockRedis, FaultDashboardPowerOutput) {
		t.Error("expected the dashboard power output fault to be raised")
	}
	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked, got %v", got)
	}
}

// The rollback that could not work is gone: entering Parked must never leave
// the dashboard dark on a scooter that reports itself parked.
func TestEnterParked_NoDashboardRollback(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	mockIO.failOutput("engine_brake", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateParked)

	if !mockIO.getDigitalOutput("dashboard_power") {
		t.Error("a failed engine brake write must not tear the dashboard back down")
	}
}

// A dashboard power failure entering ready-to-drive keeps the engine power cut
// and leaves drive mode honestly, rather than sitting in it with a live motor
// and no rider-visible state.
func TestEnterReadyToDrive_DashboardFailureLeavesDriveMode(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalInput("kickstand", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	system.dashboardReady = true
	system.initialized = true
	mockIO.failOutput("dashboard_power", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateReadyToDrive)

	if mockIO.getDigitalOutput("engine_power") {
		t.Error("the engine power cut must survive: it compensates this action's own side effect")
	}
	if !faultActive(mockRedis, FaultDashboardPowerOutput) {
		t.Error("expected the dashboard power output fault to be raised")
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if system.machine.CurrentState() == fsm.StateParked {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected the machine to fall back to StateParked, got %v", got)
	}
	if !mockIO.getDigitalOutput("engine_brake") {
		t.Error("the engine brake must be engaged once the machine reaches Parked")
	}
}

// A GPIO failure entering drive mode must not stop the transition. Guards
// decide whether a transition happens; entry actions are side effects.
func TestEnterReadyToDrive_EnginePowerFailureStillEntersDriveMode(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalInput("kickstand", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("brake_left", true)
	system.dashboardReady = true
	mockIO.failOutput("engine_power", fmt.Errorf("gpio line busy"))

	_ = system.machine.SetState(fsm.StateReadyToDrive)

	if got := system.machine.CurrentState(); got != fsm.StateReadyToDrive {
		t.Errorf("expected StateReadyToDrive, got %v", got)
	}
	if !faultActive(mockRedis, FaultEnginePowerOutput) {
		t.Error("expected the engine power output fault to be raised")
	}
	// The work below the failed write still ran.
	if !mockIO.getDigitalOutput("engine_brake") {
		t.Error("the engine brake write must still follow the levers after a failed power write")
	}
}

// ===== Smuggled Predicate Tests =====

// The shutdown abort veto applies to every dispatch path now, not only to the
// Redis unlock handler it used to live in.
func TestCanAbortShutdown_GuardsTheAbortTransition(t *testing.T) {
	system, _, _ := restoreTestSystem(t)
	if err := system.machine.SetState(fsm.StateShuttingDown); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.dbcPoweroffSent.Store(true)

	system.machine.Send(librefsm.Event{ID: fsm.EvUnlock})
	time.Sleep(50 * time.Millisecond)

	if got := system.machine.CurrentState(); got != fsm.StateShuttingDown {
		t.Errorf("a halted DBC must block the abort, got %v", got)
	}

	system.dbcPoweroffSent.Store(false)
	system.machine.Send(librefsm.Event{ID: fsm.EvUnlock})
	time.Sleep(50 * time.Millisecond)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected the abort to run once the DBC is not halting, got %v", got)
	}
}

// Turning brake hibernation off must still let the rider cancel by releasing
// the levers: the setting gates entry, not the events.
func TestBrakeHibernation_SettingGatesEntryNotCancel(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	system.brakeHibernationEnabled = true
	system.initialized = true
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	mockIO.setDigitalInput("brake_left", true)
	mockIO.setDigitalInput("brake_right", true)
	system.checkHibernationConditions()
	time.Sleep(50 * time.Millisecond)
	if got := system.machine.CurrentState(); got != fsm.StateHibernationInitialHold {
		t.Fatalf("expected StateHibernationInitialHold, got %v", got)
	}

	// The rider turns the setting off mid-hold, then releases the levers.
	system.mu.Lock()
	system.brakeHibernationEnabled = false
	system.mu.Unlock()
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	system.checkHibernationConditions()
	time.Sleep(50 * time.Millisecond)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("releasing the levers must cancel the hold, got %v", got)
	}
}

// With the setting off, holding both levers goes nowhere.
func TestBrakeHibernation_DisabledBlocksEntry(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	system.brakeHibernationEnabled = false
	system.initialized = true
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}

	mockIO.setDigitalInput("brake_left", true)
	mockIO.setDigitalInput("brake_right", true)
	system.checkHibernationConditions()
	time.Sleep(50 * time.Millisecond)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked with brake hibernation disabled, got %v", got)
	}
}

// ===== Hibernation Force Window Tests =====

// The guard on the force transition replaces the brake recheck the hand-rolled
// timer callback used to do, so a force timeout with the levers released must
// still go nowhere.
func TestHibernationForce_GuardedOnBrakes(t *testing.T) {
	cases := []struct {
		name    string
		pressed bool
		want    librefsm.StateID
	}{
		{name: "both levers held", pressed: true, want: fsm.StateHibernationConfirm},
		{name: "levers released", pressed: false, want: fsm.StateHibernationAwaitingConfirm},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			system, mockIO, _ := restoreTestSystem(t)
			mockIO.setDigitalInput("brake_left", tc.pressed)
			mockIO.setDigitalInput("brake_right", tc.pressed)

			if err := system.machine.SetState(fsm.StateHibernationAwaitingConfirm); err != nil {
				t.Fatalf("SetState: %v", err)
			}
			system.machine.Send(librefsm.Event{ID: fsm.EvHibernationForceTimeout})

			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				if system.machine.CurrentState() == tc.want {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if got := system.machine.CurrentState(); got != tc.want {
				t.Errorf("expected %v, got %v", tc.want, got)
			}
		})
	}
}

// Entering awaiting-confirm arms the force timer, and leaving the state cancels
// it without any manual teardown.
func TestHibernationForce_TimerScopedToState(t *testing.T) {
	system, _, _ := restoreTestSystem(t)

	if err := system.machine.SetState(fsm.StateHibernationAwaitingConfirm); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if !system.machine.TimerActive(fsm.TimerHibernationForce) {
		t.Fatal("expected the force timer to be armed on entry")
	}

	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	if system.machine.TimerActive(fsm.TimerHibernationForce) {
		t.Error("expected the force timer to be cancelled on state exit")
	}
}

// ===== Boot State Restore Tests =====

// restoreTestSystem brings up a system with the FSM started and the inputs a
// boot restore reads, without touching the real Start() path.
func restoreTestSystem(t *testing.T) (*VehicleSystem, *mockHardwareIO, *mockMessagingClient) {
	t.Helper()
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", false) // locked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)
	initTestFSM(t, system)
	return system, mockIO, mockRedis
}

// A saved state the machine has no state for must never reach SetState, which
// would hand it a StateID that fails identically on every restart.
func TestRestoreFSMState_UnknownStateDeclined(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)

	system.restoreFSMState(types.SystemState("wat"))

	if got := system.machine.CurrentState(); got != fsm.StateStandby {
		t.Errorf("expected StateStandby after declining an unknown state, got %v", got)
	}
	if !mockIO.getDigitalOutput("engine_brake") {
		t.Error("declined restore must leave the engine brake engaged")
	}
	if mockIO.getDigitalOutput("engine_power") {
		t.Error("declined restore must leave engine power cut")
	}
}

// StateUpdating has no transition in or out, so restoring into it would strand
// the machine for the rest of the power session.
func TestRestoreFSMState_UpdatingDeclined(t *testing.T) {
	system, _, _ := restoreTestSystem(t)

	system.restoreFSMState(types.StateUpdating)

	if got := system.machine.CurrentState(); got != fsm.StateStandby {
		t.Errorf("expected StateStandby after declining updating, got %v", got)
	}
}

// A declined restore of a stationary state that finds the steering unlocked
// arms the lock, because Standby was entered from machine.Start() and
// EnterStandby's from-parked arm never ran. The restore only records the intent;
// Start() does the arming once its own handlebar_position callback is
// registered, otherwise the positioning window's temporary callback would be
// overwritten and expire against nothing.
func TestRestoreFSMState_DeclineArmsSteeringLock(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	system.cancelHandlebarLock()
	mockRedis.restoreAttempt = string(types.StateParked)

	system.restoreFSMState(types.StateParked)

	system.mu.RLock()
	armedTooEarly := system.handlebarDone != nil
	system.mu.RUnlock()
	if armedTooEarly {
		t.Error("the lock must not be armed from inside the restore")
	}
	if !system.steeringLockPending {
		t.Fatal("declined restore with the steering unlocked should mark the lock pending")
	}

	system.lockSteeringAfterDeclinedRestore()

	system.mu.RLock()
	armed := system.handlebarDone != nil
	system.mu.RUnlock()
	if !armed {
		t.Error("declined restore with the steering unlocked should arm the lock")
	}
	if system.steeringLockPending {
		t.Error("the pending mark should be consumed by the arming")
	}
	system.cancelHandlebarLock()
}

// A locked steering after a declined restore needs no actuation, and the
// pending mark must still be consumed so a later call cannot re-arm it.
func TestRestoreFSMState_DeclineLeavesLockedSteeringAlone(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.setDigitalInput("handlebar_lock_sensor", false) // locked
	system.cancelHandlebarLock()
	mockRedis.restoreAttempt = string(types.StateStandby)

	system.restoreFSMState(types.StateStandby)
	system.lockSteeringAfterDeclinedRestore()

	system.mu.RLock()
	armed := system.handlebarDone != nil
	system.mu.RUnlock()
	if armed {
		t.Error("a locked steering should not be actuated")
	}
	if system.steeringLockPending {
		t.Error("the pending mark should be consumed even when nothing is actuated")
	}
}

// A declined restore of a state that may have been moving leaves the steering
// alone: Standby after the decline is no evidence the vehicle is stationary.
func TestRestoreFSMState_DeclineOfMovingStateLeavesSteeringAlone(t *testing.T) {
	cases := []struct {
		name   string
		saved  types.SystemState
		marker types.SystemState
	}{
		{name: "interrupted ready-to-drive", saved: types.StateReadyToDrive, marker: types.StateReadyToDrive},
		{name: "interrupted hop-on", saved: types.StateHopOn, marker: types.StateHopOn},
		{name: "unknown state", saved: types.SystemState("wat")},
		{name: "updating", saved: types.StateUpdating},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			system, mockIO, mockRedis := restoreTestSystem(t)
			mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
			system.cancelHandlebarLock()
			mockRedis.restoreAttempt = string(tc.marker)

			system.restoreFSMState(tc.saved)
			system.lockSteeringAfterDeclinedRestore()

			if got := system.machine.CurrentState(); got != fsm.StateStandby {
				t.Fatalf("expected the restore to be declined into StateStandby, got %v", got)
			}
			if !faultActive(mockRedis, FaultStateRestoreRefused) {
				t.Error("expected the state restore fault to be raised")
			}
			system.mu.RLock()
			armed := system.handlebarDone != nil
			system.mu.RUnlock()
			if armed {
				t.Error("the steering lock must not be armed after declining a possibly moving state")
				system.cancelHandlebarLock()
			}
		})
	}
}

// A clean restore never marks the lock pending, so Start()'s call is a no-op.
func TestRestoreFSMState_CleanRestoreDoesNotArmSteeringLock(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	mockIO.setDigitalInput("handlebar_lock_sensor", true) // unlocked
	system.cancelHandlebarLock()

	system.restoreFSMState(types.StateParked)
	system.lockSteeringAfterDeclinedRestore()

	system.mu.RLock()
	armed := system.handlebarDone != nil
	system.mu.RUnlock()
	if armed {
		t.Error("a clean restore should not arm the steering lock")
	}
}

// A shutting-down save is handed to the second restore path in Start(), not
// refused: nothing is asserted and the machine stays where it is.
func TestRestoreFSMState_ShuttingDownHandedOver(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	mockIO.setDigitalOutput("engine_power", true)

	system.restoreFSMState(types.StateShuttingDown)

	if got := system.machine.CurrentState(); got != fsm.StateStandby {
		t.Errorf("expected StateStandby, got %v", got)
	}
	if !mockIO.getDigitalOutput("engine_power") {
		t.Error("handing shutting-down over must not assert the motor-safe outputs")
	}
}

// The crash-loop regression. A failing GPIO write inside the entry action used
// to abort Start(), which main.go turns into a Fatalf, so systemd restarted the
// service into the same saved state and the same failing write, forever.
// restoreFSMState must now return normally and leave the machine where the
// library already committed it.
func TestRestoreFSMState_EntryActionFailureDoesNotAbort(t *testing.T) {
	system, mockIO, _ := restoreTestSystem(t)
	mockIO.failOutput("dashboard_power", fmt.Errorf("gpio line busy"))

	system.restoreFSMState(types.StateParked)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked after a failed entry action, got %v", got)
	}
}

// v0.6.0 fires the state change callback before returning the entry error, so
// Redis learns about the state the machine is actually in.
func TestRestoreFSMState_EntryActionFailureStillPublishes(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockIO.failOutput("dashboard_power", fmt.Errorf("gpio line busy"))

	system.restoreFSMState(types.StateParked)

	mockRedis.mu.Lock()
	published := append([]types.SystemState(nil), mockRedis.publishedStates...)
	mockRedis.mu.Unlock()
	found := false
	for _, s := range published {
		if s == types.StateParked {
			found = true
		}
	}
	if !found {
		t.Errorf("expected parked to be published despite the failed entry action, got %v", published)
	}
}

// A marker naming the state we are about to restore means the last attempt at
// it never ran to a conclusion. Decline rather than repeat it.
func TestRestoreFSMState_InterruptedAttemptDeclined(t *testing.T) {
	system, mockIO, mockRedis := restoreTestSystem(t)
	mockRedis.restoreAttempt = string(types.StateParked)

	system.restoreFSMState(types.StateParked)

	if got := system.machine.CurrentState(); got != fsm.StateStandby {
		t.Errorf("expected StateStandby after declining an interrupted restore, got %v", got)
	}
	if !mockIO.getDigitalOutput("engine_brake") {
		t.Error("declined restore must leave the engine brake engaged")
	}
	if mockIO.getDigitalOutput("engine_power") {
		t.Error("declined restore must leave engine power cut")
	}
	mockRedis.mu.Lock()
	marker := mockRedis.restoreAttempt
	mockRedis.mu.Unlock()
	if marker != "" {
		t.Errorf("the marker must be cleared after acting on it, got %q", marker)
	}
}

// Each refusal raises the restore fault with its own reason, and nothing on the
// way to Standby clears it again.
func TestRestoreFSMState_RefusalsRaiseFault(t *testing.T) {
	cases := []struct {
		name  string
		saved types.SystemState
		want  string
	}{
		{
			name:  "unknown state",
			saved: types.SystemState("wat"),
			want:  `saved state "wat" is not a state this vehicle can restore, forced to stand-by`,
		},
		{
			name:  "updating",
			saved: types.StateUpdating,
			want:  `saved state "updating" cannot be left once entered, forced to stand-by`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			system, _, mockRedis := restoreTestSystem(t)

			system.restoreFSMState(tc.saved)

			if !faultActive(mockRedis, FaultStateRestoreRefused) {
				t.Fatal("expected the state restore fault to be raised")
			}
			if got := faultDescription(mockRedis, FaultStateRestoreRefused); got != tc.want {
				t.Errorf("description:\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestRestoreFSMState_InterruptedAttemptRaisesFault(t *testing.T) {
	system, _, mockRedis := restoreTestSystem(t)
	mockRedis.restoreAttempt = string(types.StateParked)

	system.restoreFSMState(types.StateParked)

	want := `restore of saved state "parked" was already interrupted once, forced to stand-by`
	if got := faultDescription(mockRedis, FaultStateRestoreRefused); got != want {
		t.Errorf("description:\n got %q\nwant %q", got, want)
	}
	if !faultActive(mockRedis, FaultStateRestoreRefused) {
		t.Error("expected the state restore fault to be raised")
	}
}

// A restore that runs raises nothing.
func TestRestoreFSMState_CleanRestoreRaisesNoFault(t *testing.T) {
	system, _, mockRedis := restoreTestSystem(t)

	system.restoreFSMState(types.StateParked)

	if faultActive(mockRedis, FaultStateRestoreRefused) {
		t.Error("a clean restore must not raise the state restore fault")
	}
}

// A marker for some other state is not about this restore.
func TestRestoreFSMState_MarkerForAnotherStateIgnored(t *testing.T) {
	system, _, mockRedis := restoreTestSystem(t)
	mockRedis.restoreAttempt = string(types.StateReadyToDrive)

	system.restoreFSMState(types.StateParked)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked, got %v", got)
	}
}

// A clean restore leaves no marker behind.
func TestRestoreFSMState_CleanRestoreClearsMarker(t *testing.T) {
	system, _, mockRedis := restoreTestSystem(t)

	system.restoreFSMState(types.StateParked)

	if got := system.machine.CurrentState(); got != fsm.StateParked {
		t.Errorf("expected StateParked, got %v", got)
	}
	mockRedis.mu.Lock()
	sets := append([]string(nil), mockRedis.restoreAttemptSets...)
	clears := mockRedis.restoreAttemptClears
	marker := mockRedis.restoreAttempt
	mockRedis.mu.Unlock()
	if len(sets) != 1 || sets[0] != string(types.StateParked) {
		t.Errorf("expected the marker to be set once to parked, got %v", sets)
	}
	if clears == 0 {
		t.Error("expected the marker to be cleared after a clean restore")
	}
	if marker != "" {
		t.Errorf("expected no marker left behind, got %q", marker)
	}
}

// rtdLockTestSetup brings a fresh VehicleSystem up in ready-to-drive with the
// hardware inputs that match: kickstand up, no brakes, dashboard ready,
// seatbox closed.
func rtdLockTestSetup(t *testing.T) (*VehicleSystem, *mockHardwareIO) {
	t.Helper()
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("kickstand", false) // up
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", false) // unlocked
	mockIO.setDigitalInput("seatbox_lock_sensor", true)

	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateReadyToDrive); err != nil {
		t.Fatalf("SetState ReadyToDrive: %v", err)
	}
	system.initialized = true
	system.dashboardReady = true
	system.handlebarUnlocked = true

	return system, mockIO
}

// Lock command from ready-to-drive must not shut the vehicle down: drive
// requires an explicit force-lock (Redis force-lock command, or the keycard
// triple-tap-with-brake gesture).
func TestHandleStateRequest_LockFromReadyToDrive_Rejected(t *testing.T) {
	system, _ := rtdLockTestSetup(t)

	err := system.handleStateRequest("lock")
	if err == nil {
		t.Fatalf("handleStateRequest(lock) from ReadyToDrive must return error, got nil")
	}
	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("State must remain ReadyToDrive after rejected lock, got %v", system.getCurrentState())
	}
}

// EvLock dispatched directly to the FSM in ready-to-drive must be a no-op
// (the transition has been removed from the definition).
func TestFSM_EvLockFromReadyToDrive_NoTransition(t *testing.T) {
	system, _ := rtdLockTestSetup(t)

	system.machine.Send(librefsm.Event{ID: fsm.EvLock})
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("EvLock must not transition from ReadyToDrive, got %v", system.getCurrentState())
	}
}

// A single keycard tap in ready-to-drive must not shut the vehicle down.
func TestKeycardAuth_SingleTapFromReadyToDrive_NoShutdown(t *testing.T) {
	system, _ := rtdLockTestSetup(t)

	if err := system.keycardAuthPassed(); err != nil {
		t.Fatalf("keycardAuthPassed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateReadyToDrive {
		t.Errorf("Single keycard tap must not transition from ReadyToDrive, got %v", system.getCurrentState())
	}
}

// EvForceLock from ready-to-drive must transition through graceful shutdown.
func TestFSM_EvForceLockFromReadyToDrive_GoesToShuttingDown(t *testing.T) {
	system, _ := rtdLockTestSetup(t)

	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvForceLock}); err != nil {
		t.Fatalf("send force-lock: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("EvForceLock from ReadyToDrive must reach ShuttingDown, got %v", system.getCurrentState())
	}
}

// Keycard triple-tap with at least one brake pressed must force-lock from
// ready-to-drive (the only keycard-driven path that can shut down from drive).
func TestKeycardAuth_TripleTapWithBrakeFromReadyToDrive_ForceLocks(t *testing.T) {
	system, mockIO := rtdLockTestSetup(t)

	mockIO.setDigitalInput("brake_left", true)

	for i := 0; i < 3; i++ {
		if err := system.keycardAuthPassed(); err != nil {
			t.Fatalf("tap %d: %v", i+1, err)
		}
	}
	time.Sleep(50 * time.Millisecond)

	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("Three keycard taps with brake from RTD must reach ShuttingDown, got %v", system.getCurrentState())
	}
}

func TestHandleSettingsUpdateLockOnDisconnect(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "30"

	if err := system.handleSettingsUpdate("scooter.lock-on-bluetooth-disconnect-seconds"); err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}
	system.mu.RLock()
	got := system.lockOnBleDisconnectSeconds
	system.mu.RUnlock()
	if got != 30 {
		t.Errorf("expected 30 seconds, got %d", got)
	}
}

func TestHandleSettingsUpdateLockOnDisconnectFloor(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "3" // below the 5s floor

	if err := system.handleSettingsUpdate("scooter.lock-on-bluetooth-disconnect-seconds"); err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}
	system.mu.RLock()
	got := system.lockOnBleDisconnectSeconds
	system.mu.RUnlock()
	if got != 5 {
		t.Errorf("expected clamp to 5, got %d", got)
	}
}

func TestHandleSettingsUpdateLockOnDisconnectDisabled(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "0"

	if err := system.handleSettingsUpdate("scooter.lock-on-bluetooth-disconnect-seconds"); err != nil {
		t.Fatalf("handleSettingsUpdate failed: %v", err)
	}
	system.mu.RLock()
	got := system.lockOnBleDisconnectSeconds
	system.mu.RUnlock()
	if got != 0 {
		t.Errorf("expected 0 (disabled), got %d", got)
	}
}

func TestHandleSettingsUpdateLockOnDisconnectInvalid(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	mockRedis.hashFieldValue = "not-a-number"
	if err := system.handleSettingsUpdate("scooter.lock-on-bluetooth-disconnect-seconds"); err == nil {
		t.Error("expected error for invalid value")
	}
}

func TestClampLockOnDisconnectNegative(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	if got := system.clampLockOnDisconnect(-3); got != 0 {
		t.Errorf("expected negative input to clamp to 0, got %d", got)
	}
}

// parkedTestSystem brings a fresh VehicleSystem up in StateParked with inputs
// matching a parked scooter (kickstand down, no brakes, seatbox/handlebar locked).
func parkedTestSystem(t *testing.T) (*VehicleSystem, *mockHardwareIO, *mockMessagingClient) {
	t.Helper()
	system, mockIO, mockRedis := newTestVehicleSystem()
	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)
	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	system.initialized = true
	return system, mockIO, mockRedis
}

func TestKeyless_ArmsOnDisconnectEdgeWhenParked(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	if err := system.handleBleStatusChange("disconnected"); err != nil {
		t.Fatalf("handleBleStatusChange: %v", err)
	}
	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if !active {
		t.Fatal("expected countdown active after connected->disconnected edge while parked")
	}
}

func TestKeyless_NoArmWithoutConnectedEdge(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "" // never observed "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("must not arm without a connected->disconnected edge")
	}
}

func TestKeyless_NoArmWhenDisabled(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 0 // feature off
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("must not arm when the setting is 0 (disabled)")
	}
}

func TestKeyless_NoArmOutsideParked(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("SetState Standby: %v", err)
	}
	system.initialized = true
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("must not arm outside parked")
	}
}

func TestKeyless_ReconnectCancelsCountdown(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	_ = system.handleBleStatusChange("connected")
	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("reconnect must cancel the countdown")
	}
}

func TestKeyless_ExpiryReachesShuttingDown(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	// The timer fires EvAutoStandbyTimeout; send it directly to avoid a 10s wait.
	if err := system.machine.SendSync(librefsm.Event{ID: fsm.EvAutoStandbyTimeout}); err != nil {
		t.Fatalf("send timeout: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if system.getCurrentState() != types.StateShuttingDown {
		t.Errorf("expected shutting-down after countdown expiry, got %v", system.getCurrentState())
	}
}

func TestKeyless_InteractionCancels_IdleDisabled(t *testing.T) {
	system, _, _ := parkedTestSystem(t) // autoStandbySeconds defaults to 0
	system.mu.Lock()
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	system.resetAutoStandbyTimer() // simulates brake/kickstand/seatbox interaction

	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("interaction must cancel the countdown even when idle auto-standby is disabled")
	}
}

func TestKeyless_InteractionCancels_IdleEnabled(t *testing.T) {
	system, _, _ := parkedTestSystem(t)
	system.mu.Lock()
	system.autoStandbySeconds = 900
	system.lockOnBleDisconnectSeconds = 10
	system.lastBleStatus = "connected"
	system.mu.Unlock()

	_ = system.handleBleStatusChange("disconnected")
	system.resetAutoStandbyTimer()

	system.mu.RLock()
	active := system.keylessCountdownActive
	system.mu.RUnlock()
	if active {
		t.Fatal("interaction must cancel the countdown when idle auto-standby is enabled")
	}
}

func TestBleCallbackWired(t *testing.T) {
	_, _, mockRedis := newTestVehicleSystem()
	if mockRedis.callbacks.BleCallback == nil {
		t.Fatal("BleCallback was not wired in SetCallbacks")
	}
	// The wired callback must route into the BLE edge handler without error.
	if err := mockRedis.callbacks.BleCallback("connected"); err != nil {
		t.Fatalf("BleCallback returned error: %v", err)
	}
}

// ===== Blinker Switch (GPIO) Tests =====

func TestHandleBlinkerChangeLeftOn(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("blinker_left", true)
	if err := system.handleBlinkerChange("blinker_left", true); err != nil {
		t.Fatalf("handleBlinkerChange failed: %v", err)
	}
	defer system.stopBlinker()

	if system.getBlinkerState() != BlinkerLeft {
		t.Errorf("Expected BlinkerLeft, got %v", system.getBlinkerState())
	}
	if len(mockRedis.setBlinkerSwitches) != 1 || mockRedis.setBlinkerSwitches[0] != "left" {
		t.Errorf("Expected switch 'left' published, got %v", mockRedis.setBlinkerSwitches)
	}
	if len(mockRedis.publishedButtonEvents) != 1 || mockRedis.publishedButtonEvents[0] != "blinker:left:on" {
		t.Errorf("Expected blinker:left:on event, got %v", mockRedis.publishedButtonEvents)
	}
}

func TestHandleBlinkerChangeHazardBothOn(t *testing.T) {
	// Hazard button: both switch inputs go active. The second event's handler
	// sees the first switch already active in the input cache.
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("blinker_left", true)
	mockIO.setDigitalInput("blinker_right", true)
	if err := system.handleBlinkerChange("blinker_right", true); err != nil {
		t.Fatalf("handleBlinkerChange failed: %v", err)
	}
	defer system.stopBlinker()

	if system.getBlinkerState() != BlinkerBoth {
		t.Errorf("Expected BlinkerBoth, got %v", system.getBlinkerState())
	}
	if len(mockRedis.setBlinkerSwitches) != 1 || mockRedis.setBlinkerSwitches[0] != "both" {
		t.Errorf("Expected switch 'both' published, got %v", mockRedis.setBlinkerSwitches)
	}
	if len(mockRedis.publishedButtonEvents) != 1 || mockRedis.publishedButtonEvents[0] != "blinker:right:on" {
		t.Errorf("Expected blinker:right:on event, got %v", mockRedis.publishedButtonEvents)
	}
}

func TestHandleBlinkerChangeHazardReleaseOneSide(t *testing.T) {
	// Releasing one side of a hazard pair transitions both -> right, and the
	// PUBSUB event must carry the released edge, not the combined state.
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("blinker_left", true)
	mockIO.setDigitalInput("blinker_right", true)
	if err := system.handleBlinkerChange("blinker_right", true); err != nil {
		t.Fatalf("hazard setup failed: %v", err)
	}

	mockIO.setDigitalInput("blinker_left", false)
	if err := system.handleBlinkerChange("blinker_left", false); err != nil {
		t.Fatalf("handleBlinkerChange failed: %v", err)
	}
	defer system.stopBlinker()

	if system.getBlinkerState() != BlinkerRight {
		t.Errorf("Expected BlinkerRight after releasing left, got %v", system.getBlinkerState())
	}
	if n := len(mockRedis.setBlinkerSwitches); n != 2 || mockRedis.setBlinkerSwitches[1] != "right" {
		t.Errorf("Expected switch 'right' published, got %v", mockRedis.setBlinkerSwitches)
	}
	if n := len(mockRedis.publishedButtonEvents); n != 2 || mockRedis.publishedButtonEvents[1] != "blinker:left:off" {
		t.Errorf("Expected blinker:left:off event, got %v", mockRedis.publishedButtonEvents)
	}
}

func TestHandleBlinkerChangeAllOff(t *testing.T) {
	system, mockIO, mockRedis := newTestVehicleSystem()

	mockIO.setDigitalInput("blinker_right", true)
	if err := system.handleBlinkerChange("blinker_right", true); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	mockIO.setDigitalInput("blinker_right", false)
	if err := system.handleBlinkerChange("blinker_right", false); err != nil {
		t.Fatalf("handleBlinkerChange failed: %v", err)
	}

	if system.getBlinkerState() != BlinkerOff {
		t.Errorf("Expected BlinkerOff, got %v", system.getBlinkerState())
	}
	last := len(mockRedis.setBlinkerSwitches) - 1
	if mockRedis.setBlinkerSwitches[last] != "off" {
		t.Errorf("Expected switch 'off' published, got %v", mockRedis.setBlinkerSwitches)
	}
	if got := mockRedis.publishedButtonEvents[len(mockRedis.publishedButtonEvents)-1]; got != "blinker:right:off" {
		t.Errorf("Expected blinker:right:off event, got %v", got)
	}
	foundOffCue := false
	for _, cue := range mockIO.pwmCues {
		if cue == 9 { // LED_BLINK_NONE
			foundOffCue = true
		}
	}
	if !foundOffCue {
		t.Errorf("Expected PWM cue 9 (LED_BLINK_NONE) played, got %v", mockIO.pwmCues)
	}
}

func TestHandleBlinkerChangePeerReadErrorFallsBackToLastState(t *testing.T) {
	// If the peer switch can't be read, the handler must fall back to the
	// last known blinker state instead of assuming the peer is inactive.
	system, mockIO, _ := newTestVehicleSystem()

	mockIO.setDigitalInput("blinker_left", true)
	if err := system.handleBlinkerChange("blinker_left", true); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	mockIO.setInputErrs(map[string]error{"blinker_left": fmt.Errorf("ioctl failed")})
	mockIO.setDigitalInput("blinker_right", true)
	if err := system.handleBlinkerChange("blinker_right", true); err != nil {
		t.Fatalf("handleBlinkerChange failed: %v", err)
	}
	defer system.stopBlinker()

	if system.getBlinkerState() != BlinkerBoth {
		t.Errorf("Expected BlinkerBoth via fallback (left was last known active), got %v", system.getBlinkerState())
	}
}

func TestHandleBlinkerChangeUnexpectedChannel(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	if err := system.handleBlinkerChange("horn", true); err == nil {
		t.Error("Expected error for unexpected channel")
	}
}

// A map download that ends while the vehicle sits in standby must not switch
// off a display nobody asked it to switch off. Only a power change the
// shutdown path actually deferred may be applied on release.
func TestReleaseMapDownloadHold_NoDeferral_LeavesDbcPowered(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	// Display is up for a reason of its own (an operator turned it on), so
	// nothing was deferred.
	system.mu.Lock()
	system.mapDownloading = true
	system.deferredDashboardPower = nil
	system.mu.Unlock()

	system.releaseMapDownloadHold("test: download finished")

	if n := countPublishedMessages(mockRedis, "dbc:command", "poweroff"); n != 0 {
		t.Fatalf("expected no dbc:command poweroff with nothing deferred, got %d", n)
	}
}

// The same release must still carry out a power off the shutdown path deferred
// while the hold was set, since that decision was the state machine's.
func TestReleaseMapDownloadHold_DeferredOff_PowersDown(t *testing.T) {
	system, _, mockRedis := newTestVehicleSystem()
	initTestFSM(t, system)

	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	powerOff := false
	system.mu.Lock()
	system.mapDownloading = true
	system.deferredDashboardPower = &powerOff
	system.mu.Unlock()

	system.releaseMapDownloadHold("test: download finished")

	if n := countPublishedMessages(mockRedis, "dbc:command", "poweroff"); n != 1 {
		t.Fatalf("expected exactly one dbc:command poweroff for a deferred off, got %d", n)
	}
}

// Applying a map delta keeps the DBC busy for minutes, far past the short
// courtesy window a plain download gets. The dashboard asks for the longer cap
// when it starts installing, and that must also rescue a shutdown that has
// already started counting down the short one.
func TestMapInstallHold_UsesLongerCap(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	system.mu.Lock()
	if got := system.mapHoldMax(); got != dbcMapDownloadHoldMax {
		t.Fatalf("download hold cap = %v, want %v", got, dbcMapDownloadHoldMax)
	}
	system.mu.Unlock()

	if err := system.handleDbcHoldRequest("map-download"); err != nil {
		t.Fatalf("map-download: %v", err)
	}
	system.mu.Lock()
	system.startMapHoldTimer() // shutdown began while only downloading
	genBefore := system.mapHoldGeneration
	system.mu.Unlock()

	if err := system.handleDbcHoldRequest("map-install"); err != nil {
		t.Fatalf("map-install: %v", err)
	}
	system.mu.Lock()
	defer system.mu.Unlock()
	if !system.mapInstalling || !system.mapDownloading {
		t.Fatalf("install hold not recorded: downloading=%v installing=%v", system.mapDownloading, system.mapInstalling)
	}
	if got := system.mapHoldMax(); got != dbcMapInstallHoldMax {
		t.Fatalf("install hold cap = %v, want %v", got, dbcMapInstallHoldMax)
	}
	if system.mapHoldGeneration == genBefore {
		t.Fatal("a running short timer was not restarted with the install cap")
	}
	system.stopMapHoldTimer()
}

// The dashboard repeats map-install while it works. Each request must push the
// deadline out, or a long rebuild would still be cut off at the first cap.
func TestMapInstallHold_HeartbeatRestartsTheCap(t *testing.T) {
	system, _, _ := newTestVehicleSystem()

	if err := system.handleDbcHoldRequest("map-install"); err != nil {
		t.Fatalf("map-install: %v", err)
	}
	system.mu.Lock()
	system.startMapHoldTimer() // the shutdown that began while installing
	genBefore := system.mapHoldGeneration
	system.mu.Unlock()

	if err := system.handleDbcHoldRequest("map-install"); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	system.mu.Lock()
	defer system.mu.Unlock()
	if system.mapHoldGeneration == genBefore {
		t.Fatal("a repeated map-install did not restart the running cap")
	}
	system.stopMapHoldTimer()
}

// A request outside a shutdown has no timer to restart and must not start one:
// the cap only runs once a power-off is actually being deferred.
func TestMapInstallHold_HeartbeatWithoutShutdownStartsNoTimer(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	for i := 0; i < 3; i++ {
		if err := system.handleDbcHoldRequest("map-install"); err != nil {
			t.Fatalf("map-install: %v", err)
		}
	}
	system.mu.Lock()
	defer system.mu.Unlock()
	if system.mapHoldTimer != nil {
		t.Fatal("heartbeats must not start the shutdown cap by themselves")
	}
}

func TestMapInstallHold_ReleaseRestoresShortCap(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateStandby); err != nil {
		t.Fatalf("SetState: %v", err)
	}
	system.initialized = true

	if err := system.handleDbcHoldRequest("map-install"); err != nil {
		t.Fatalf("map-install: %v", err)
	}
	system.releaseMapDownloadHold("test: install finished")

	system.mu.Lock()
	defer system.mu.Unlock()
	if system.mapDownloading || system.mapInstalling {
		t.Fatalf("hold not cleared: downloading=%v installing=%v", system.mapDownloading, system.mapInstalling)
	}
	if got := system.mapHoldMax(); got != dbcMapDownloadHoldMax {
		t.Fatalf("cap after release = %v, want %v", got, dbcMapDownloadHoldMax)
	}
}

func TestDbcHoldRequest_RejectsUnknownAction(t *testing.T) {
	system, _, _ := newTestVehicleSystem()
	if err := system.handleDbcHoldRequest("map-bogus"); err == nil {
		t.Fatal("expected an error for an unknown hold action")
	}
}

// ===== Brake-light suppression while the scootui-qt menu is open =====
//
// Menu navigation taps skip the on-cue, but a lever held when the menu opened
// must not leave the brake light stuck on.

func brakeCuesContain(cues []int, want int) bool {
	for _, c := range cues {
		if c == want {
			return true
		}
	}
	return false
}

// bringUpParked wires the inputs and state of a parked scooter with the
// dashboard up, where the menu exists.
func bringUpParked(t *testing.T, system *VehicleSystem, mockIO *mockHardwareIO) {
	t.Helper()
	mockIO.setDigitalInput("kickstand", true)
	mockIO.setDigitalInput("brake_left", false)
	mockIO.setDigitalInput("brake_right", false)
	mockIO.setDigitalInput("handlebar_position", false)
	mockIO.setDigitalInput("handlebar_lock_sensor", true)
	mockIO.setDigitalInput("seatbox_lock_sensor", true)
	initTestFSM(t, system)
	if err := system.machine.SetState(fsm.StateParked); err != nil {
		t.Fatalf("SetState Parked: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	system.initialized = true
	mockIO.pwmCues = nil // drop EnterParked's lights-on cues
}

// A lever held when the menu opens has its release cue run anyway, so the
// brake light returns to its parked level instead of staying at full.
func TestBrakeCue_ReleasedWhileMenuOpen_TurnsLightOff(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()
	bringUpParked(t, system, mockIO)

	mockIO.setDigitalInput("brake_right", true)
	if err := system.handleInputChange("brake_right", true); err != nil {
		t.Fatalf("press: %v", err)
	}
	if err := system.handleMenuOpen(true); err != nil {
		t.Fatalf("handleMenuOpen: %v", err)
	}

	mockIO.pwmCues = nil
	mockIO.setDigitalInput("brake_right", false)
	if err := system.handleInputChange("brake_right", false); err != nil {
		t.Fatalf("release: %v", err)
	}

	if !brakeCuesContain(mockIO.pwmCues, 5) {
		t.Errorf("releasing the last brake while the menu is open must play the off-cue (5), got %v",
			mockIO.pwmCues)
	}
}

// Navigation taps stay dark: pressing a lever while parked with the menu open
// plays no on-cue, so tapping through the menu does not flash the brake light.
func TestBrakeCue_MenuOpenWhileParked_SkipsOnCue(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()
	bringUpParked(t, system, mockIO)

	if err := system.handleMenuOpen(true); err != nil {
		t.Fatalf("handleMenuOpen: %v", err)
	}

	mockIO.pwmCues = nil
	mockIO.setDigitalInput("brake_left", true)
	if err := system.handleInputChange("brake_left", true); err != nil {
		t.Fatalf("press: %v", err)
	}

	if brakeCuesContain(mockIO.pwmCues, 4) {
		t.Errorf("pressing a lever with the menu open while parked must not play the on-cue (4), got %v",
			mockIO.pwmCues)
	}
}

// A brake-navigated screen can outlive the parked state. The stale menu-open
// flag must not keep muting the brake light once the rider is in drive mode.
func TestBrakeCue_MenuFlagInDrive_StillPlaysOnCue(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()
	bringUpParked(t, system, mockIO)

	if err := system.handleMenuOpen(true); err != nil {
		t.Fatalf("handleMenuOpen: %v", err)
	}
	if err := system.machine.SetState(fsm.StateReadyToDrive); err != nil {
		t.Fatalf("SetState ReadyToDrive: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	mockIO.setDigitalInput("brake_left", true)
	if err := system.handleInputChange("brake_left", true); err != nil {
		t.Fatalf("press: %v", err)
	}

	if !brakeCuesContain(mockIO.pwmCues, 4) {
		t.Errorf("braking in drive mode must play the on-cue (4) even with a stale menu-open flag, got %v",
			mockIO.pwmCues)
	}
}

// Closing the menu with a lever still held replays the on-cue that the
// suppression skipped when the lever went down.
func TestBrakeCue_MenuCloseWithBrakeHeld_ReplaysOnCue(t *testing.T) {
	system, mockIO, _ := newTestVehicleSystem()
	bringUpParked(t, system, mockIO)

	if err := system.handleMenuOpen(true); err != nil {
		t.Fatalf("handleMenuOpen: %v", err)
	}

	mockIO.setDigitalInput("brake_left", true)
	if err := system.handleInputChange("brake_left", true); err != nil {
		t.Fatalf("press: %v", err)
	}

	mockIO.pwmCues = nil
	if err := system.handleMenuOpen(false); err != nil {
		t.Fatalf("handleMenuOpen: %v", err)
	}

	if !brakeCuesContain(mockIO.pwmCues, 4) {
		t.Errorf("closing the menu with a brake held must replay the on-cue (4), got %v",
			mockIO.pwmCues)
	}
}
