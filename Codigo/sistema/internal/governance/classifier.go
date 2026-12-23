package governance

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	MaxDraftRisksPerVersion = 3
	MaxWhatIfPerCycle       = 2
	DriftWarningThreshold   = 0.30
)

// DecisionStatus represents the fail-closed server decision.
type DecisionStatus string

const (
	DecisionAllowed         DecisionStatus = "ALLOWED_CAT1"
	DecisionPendingApproval DecisionStatus = "PENDING_APPROVAL"
	DecisionRejected        DecisionStatus = "REJECTED"
	DecisionQuotaExceeded   DecisionStatus = "QUOTA_EXCEEDED"
)

// ProposalPayload is the strict JSON schema accepted from AI Agent Service (additionalProperties: false).
type ProposalPayload struct {
	ActionType    string   `json:"action_type"`
	TaskID        string   `json:"task_id,omitempty"`
	SummaryText   string   `json:"summary_text,omitempty"`
	NewTO         *float64 `json:"new_t_o,omitempty"`
	NewTM         *float64 `json:"new_t_m,omitempty"`
	NewTP         *float64 `json:"new_t_p,omitempty"`
	RiskProb      *float64 `json:"risk_prob,omitempty"`
	RiskImpact    *float64 `json:"risk_impact,omitempty"`
	RationaleText string   `json:"raw_rationale_unverified,omitempty"`
}

// EvalContext carries trusted server-side state (never supplied by the LLM — GF-05).
type EvalContext struct {
	ActiveDraftRisks  int
	WhatIfUsed        int
	CurrentTM         float64
	CurrentTP         float64
	HasEmpiricalEvent bool
	ReferenceMetrics  map[string]float64
}

// Decision summarizes the deterministic fail-closed classification.
type Decision struct {
	Status                    DecisionStatus
	Category                  int
	AuditEvent                string
	UnverifiedShiftWarning    bool
	RequiresDoubleConfirm     bool
	MutatesBaselineDirectly   bool
	NumericVerificationPassed bool
	Reason                    string
}

var (
	cat1Actions = map[string]bool{
		"GENERATE_STATUS_SUMMARY":    true,
		"CREATE_DRAFT_RISK":          true,
		"REQUEST_SCENARIO_SIMULATION": true,
	}
	cat2Actions = map[string]bool{
		"UPDATE_TASK_ESTIMATES":   true,
		"MODIFY_DEPENDENCY_GRAPH": true,
		"ACTIVATE_OR_MITIGATE_RISK": true,
		"UPDATE_PROJECT_BASELINE": true,
	}
	reDecimalLiteral = regexp.MustCompile(`\b\d+[.,]\d{1,2}\b`)
)

// ParseStrictProposal decodes JSON rejecting unknown fields, trailing tokens, and null (GF-03).
func ParseStrictProposal(raw []byte) (ProposalPayload, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ProposalPayload{}, errors.New("empty or null proposal")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var p ProposalPayload
	if err := dec.Decode(&p); err != nil {
		return ProposalPayload{}, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ProposalPayload{}, errors.New("trailing json tokens rejected")
	}
	return p, nil
}

// ClassifyProposal enforces the static fail-closed governance table (RF08, RF09, GF-03..GF-05).
func ClassifyProposal(raw []byte, ctx EvalContext) Decision {
	p, err := ParseStrictProposal(raw)
	if err != nil {
		return rejectPolicyViolation(err.Error())
	}
	if cat1Actions[p.ActionType] {
		return evaluateCat1(p, ctx)
	}
	if cat2Actions[p.ActionType] {
		return evaluateCat2(p, ctx)
	}
	return rejectPolicyViolation("unknown action_type: " + p.ActionType)
}

func evaluateCat1(p ProposalPayload, ctx EvalContext) Decision {
	if p.ActionType == "CREATE_DRAFT_RISK" && ctx.ActiveDraftRisks >= MaxDraftRisksPerVersion {
		return Decision{Status: DecisionQuotaExceeded, Category: 1, AuditEvent: "QUOTA_EXCEEDED", Reason: "draft_risks quota exceeded"}
	}
	if p.ActionType == "REQUEST_SCENARIO_SIMULATION" && ctx.WhatIfUsed >= MaxWhatIfPerCycle {
		return Decision{Status: DecisionQuotaExceeded, Category: 1, AuditEvent: "QUOTA_EXCEEDED", Reason: "what-if quota exceeded"}
	}
	if p.ActionType == "GENERATE_STATUS_SUMMARY" && !VerifyNumericCitations(p.SummaryText, ctx.ReferenceMetrics) {
		return rejectPolicyViolation("numeric citation mismatch against allowlist")
	}
	return Decision{Status: DecisionAllowed, Category: 1, AuditEvent: p.ActionType, NumericVerificationPassed: true}
}

func evaluateCat2(p ProposalPayload, ctx EvalContext) Decision {
	dec := Decision{
		Status:                  DecisionPendingApproval,
		Category:                2,
		AuditEvent:              "PROPOSAL_QUEUED_" + p.ActionType,
		RequiresDoubleConfirm:   p.ActionType == "UPDATE_PROJECT_BASELINE",
		MutatesBaselineDirectly: false,
	}
	if p.ActionType != "UPDATE_TASK_ESTIMATES" {
		return dec
	}
	warn, err := checkSymmetricDrift(p, ctx)
	if err != nil {
		return rejectPolicyViolation(err.Error())
	}
	dec.UnverifiedShiftWarning = warn
	if warn {
		dec.RequiresDoubleConfirm = true
	}
	return dec
}

func isValidPositiveEstimate(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func validateDriftInputs(p ProposalPayload, ctx EvalContext) error {
	if p.NewTM == nil || p.NewTP == nil {
		return errors.New("missing new estimates")
	}
	if !isValidPositiveEstimate(ctx.CurrentTM) || !isValidPositiveEstimate(ctx.CurrentTP) {
		return errors.New("invalid current estimates")
	}
	if !isValidPositiveEstimate(*p.NewTM) || !isValidPositiveEstimate(*p.NewTP) || *p.NewTM > *p.NewTP {
		return errors.New("estimates must be finite and satisfy 0 < t_m <= t_p")
	}
	return nil
}

func checkSymmetricDrift(p ProposalPayload, ctx EvalContext) (bool, error) {
	if err := validateDriftInputs(p, ctx); err != nil {
		return false, err
	}
	shiftM := math.Abs(*p.NewTM-ctx.CurrentTM) / ctx.CurrentTM
	shiftP := math.Abs(*p.NewTP-ctx.CurrentTP) / ctx.CurrentTP
	exceeded := shiftM > DriftWarningThreshold || shiftP > DriftWarningThreshold
	return exceeded && !ctx.HasEmpiricalEvent, nil
}

// VerifyNumericCitations checks cited 1- or 2-decimal numbers against reference metrics (±0.05 / ±0.01, GF-04).
func VerifyNumericCitations(text string, refs map[string]float64) bool {
	if len(refs) == 0 {
		return true
	}
	matches := reDecimalLiteral.FindAllString(text, -1)
	for _, raw := range matches {
		if !matchesAnyReference(raw, refs) {
			return false
		}
	}
	return true
}

func matchesAnyReference(raw string, refs map[string]float64) bool {
	normalized := strings.Replace(raw, ",", ".", 1)
	val, err := strconv.ParseFloat(normalized, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return false
	}
	tol := 0.05
	if parts := strings.Split(normalized, "."); len(parts) == 2 && len(parts[1]) >= 2 {
		tol = 0.01
	}
	for _, ref := range refs {
		if !math.IsNaN(ref) && math.Abs(val-ref) <= tol+1e-9 {
			return true
		}
	}
	return false
}

func rejectPolicyViolation(reason string) Decision {
	return Decision{
		Status:                  DecisionRejected,
		Category:                0,
		AuditEvent:              "SECURITY_POLICY_VIOLATION",
		MutatesBaselineDirectly: false,
		Reason:                  reason,
	}
}
