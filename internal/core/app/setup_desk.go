package app

import (
	"context"
	"time"
)

// States of a part on the setup page.
const (
	PartReady    = "ready"
	PartMissing  = "missing"
	PartRejected = "rejected"
)

// SetupItem is one part of the setup page.
type SetupItem struct {
	ReadinessItem
	// State is PartReady, PartMissing, or PartRejected for keys that archive.org
	// refused.
	State string
}

// SetupReport is the setup page.
type SetupReport struct {
	Ready     bool
	CheckedAt time.Time
	Items     []SetupItem
}

// SetupDesk shows an administrator what the server needs.
type SetupDesk struct {
	Readiness *Readiness
	// Hold is nil when the queue is never on hold.
	Hold QueueHoldControl
}

// Report returns the latest answer.
func (d *SetupDesk) Report(_ context.Context, actor Actor) (SetupReport, error) {
	if err := actor.checkAdmin(); err != nil {
		return SetupReport{}, err
	}
	return d.explain(d.Readiness.Report()), nil
}

// Check looks at every part now.
func (d *SetupDesk) Check(ctx context.Context, actor Actor) (SetupReport, error) {
	if err := actor.checkAdmin(); err != nil {
		return SetupReport{}, err
	}
	report, err := d.Readiness.Refresh(ctx)
	if err != nil {
		return SetupReport{}, err
	}
	return d.explain(report), nil
}

// explain adds the refusal of the keys, so that this page does not call ready
// what holds the queue.
func (d *SetupDesk) explain(report ReadinessReport) SetupReport {
	setup := SetupReport{Ready: report.Ready, CheckedAt: report.CheckedAt, Items: make([]SetupItem, len(report.Items))}
	for at, item := range report.Items {
		state := PartReady
		if !item.OK {
			state = PartMissing
		}
		if item.ID == PartArchiveKeys && item.OK && d.Hold != nil && d.Hold.State() == ProblemArchiveKeys {
			state, setup.Ready = PartRejected, false
		}
		setup.Items[at] = SetupItem{ReadinessItem: item, State: state}
	}
	return setup
}

// Setting is one line of the configuration as it stands in config.yaml.
type Setting struct {
	Key string
	// Value is empty for a setting that is not set.
	Value string
	// Default reports that nobody changed the value.
	Default bool
	// Hidden reports a value that is set and never shown.
	Hidden bool
}

// SettingsGroup is a part of the configuration.
type SettingsGroup struct {
	ID    string
	Items []Setting
}

// Settings is the configuration of the running server, without secrets.
type Settings struct {
	File string
	// Exists is false while the server runs with the defaults only.
	Exists bool
	// Edit is the command that opens the file, and creates it before if
	// necessary. It is empty when no editor is known.
	Edit string
	// Restart is the command that restarts the server, or empty when unknown.
	Restart string
	Groups  []SettingsGroup
}

// SettingsDesk shows an administrator the configuration.
type SettingsDesk struct {
	Read func() Settings
}

// Get returns the configuration.
func (d *SettingsDesk) Get(_ context.Context, actor Actor) (Settings, error) {
	if err := actor.checkAdmin(); err != nil {
		return Settings{}, err
	}
	return d.Read(), nil
}
