package simulation

import (
	"fmt"
	"math"
	"sort"
)

// AlertType identifies deterministic RF12 alert classes.
type AlertType string

const (
	AlertDeadlineRisk  AlertType = "P85_EXCEEDS_TARGET"
	AlertHighCritIndex AlertType = "HIGH_CRITICALITY_INDEX"
)

// Alert represents a deterministic threshold violation (RF12, independent of LLM).
type Alert struct {
	Type    AlertType
	TaskID  string
	Value   float64
	Limit   float64
	Message string
}

// AlertPolicy configures deterministic RF12 thresholds.
type AlertPolicy struct {
	TargetDays    float64
	CritThreshold float64
	IsStale       bool
}

// EvaluateAlerts produces deterministically ordered RF12 alerts (GF-05).
func EvaluateAlerts(res Result, policy AlertPolicy) []Alert {
	if policy.IsStale {
		return nil
	}
	alerts := make([]Alert, 0)
	if isValidPositive(policy.TargetDays) && !math.IsNaN(res.P85) && res.P85 > policy.TargetDays {
		alerts = append(alerts, Alert{
			Type:    AlertDeadlineRisk,
			Value:   res.P85,
			Limit:   policy.TargetDays,
			Message: fmt.Sprintf("P85 (%.2f) exceeds target_days (%.2f)", res.P85, policy.TargetDays),
		})
	}
	if isValidRatio(policy.CritThreshold) {
		alerts = append(alerts, collectCritAlerts(res.CritIndices, policy.CritThreshold)...)
	}
	return alerts
}

func collectCritAlerts(critIndices map[string]float64, threshold float64) []Alert {
	ids := make([]string, 0, len(critIndices))
	for id := range critIndices {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]Alert, 0)
	for _, id := range ids {
		ic := critIndices[id]
		if !math.IsNaN(ic) && ic > threshold {
			out = append(out, Alert{
				Type:    AlertHighCritIndex,
				TaskID:  id,
				Value:   ic,
				Limit:   threshold,
				Message: fmt.Sprintf("Task %s criticality index (%.2f) exceeds threshold (%.2f)", id, ic, threshold),
			})
		}
	}
	return out
}

func isValidPositive(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func isValidRatio(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}
