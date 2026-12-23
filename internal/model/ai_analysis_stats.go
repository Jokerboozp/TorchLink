package model

import (
	"slices"
	"strings"
)

var rootCauseCategoryAliases = map[string]string{
	"施工扬尘":  "CONSTRUCTION_DUST",
	"传感器污染": "SENSOR_POLLUTION",
	"管网微漏":  "PIPE_MICRO_LEAK",
	"电源故障":  "POWER_FAULT",
	"设备老化":  "EQUIPMENT_AGING",
	"真实火情":  "REAL_FIRE",
	"真实火警":  "REAL_FIRE",
	"其他":    "OTHER",
}

// NormalizeRootCauseCategory maps common Chinese root-cause labels to their
// canonical uppercase enum keys while preserving canonical keys and custom values.
func NormalizeRootCauseCategory(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if canonical, ok := rootCauseCategoryAliases[trimmed]; ok {
		return canonical
	}
	upper := strings.ToUpper(trimmed)
	for _, canonical := range rootCauseCategoryAliases {
		if upper == canonical {
			return canonical
		}
	}
	return trimmed
}

// AIAnalysisOutcome counts verified alarms with one AI risk level, one
// verification result and one prompt version.
type AIAnalysisOutcome struct {
	TopCategory      string `json:"topCategory,omitempty"`
	VerifiedCategory string `json:"verifiedCategory,omitempty"`
	FalsePrediction  string `json:"falsePrediction,omitempty"`
	RiskLevel        string `json:"riskLevel"`
	Result           string `json:"result"`
	PromptVersion    string `json:"promptVersion"`
	Count            int    `json:"count"`
}

// AIAnalysisStats compares AI risk levels with on-site verification results.
//
// An analysis agrees with the verification when a CRITICAL or HIGH risk was a
// real fire, or a LOW or INFO risk was not. MEDIUM is a deliberate middle
// answer and is left out of the agreement rate. MissedFires are real fires
// the analysis rated LOW or INFO, the most costly disagreement.
type AIAnalysisStats struct {
	TopComparable   int                       `json:"topComparable"`
	TopHits         int                       `json:"topHits"`
	FalseComparable int                       `json:"falseComparable"`
	FalseCorrect    int                       `json:"falseCorrect"`
	Verified        int                       `json:"verified"`
	Analyzed        int                       `json:"analyzed"`
	Matrix          map[string]map[string]int `json:"matrix"`
	ByPromptVersion map[string]int            `json:"byPromptVersion"`
	Agreement       int                       `json:"agreement"`
	Comparable      int                       `json:"comparable"`
	AgreementRate   float64                   `json:"agreementRate"`
	MissedFires     int                       `json:"missedFires"`
}

var (
	aiHighRisk = []string{"CRITICAL", "HIGH"}
	aiLowRisk  = []string{"LOW", "INFO"}
)

// SummarizeAIAnalysis builds the statistics from per-combination counts;
// verified alarms without an analysis have an empty RiskLevel.
func SummarizeAIAnalysis(outcomes []AIAnalysisOutcome) AIAnalysisStats {
	out := AIAnalysisStats{Matrix: map[string]map[string]int{}, ByPromptVersion: map[string]int{}}
	for _, o := range outcomes {
		out.Verified += o.Count
		if o.RiskLevel == "" {
			continue
		}
		out.Analyzed += o.Count
		topCat := NormalizeRootCauseCategory(o.TopCategory)
		verifiedCat := NormalizeRootCauseCategory(o.VerifiedCategory)
		if topCat != "" && verifiedCat != "" {
			out.TopComparable += o.Count
			if topCat == verifiedCat {
				out.TopHits += o.Count
			}
		}
		if (o.FalsePrediction == "yes" || o.FalsePrediction == "no") && o.Result != DispositionTest && o.Result != DispositionMaintenance {
			out.FalseComparable += o.Count
			if (o.FalsePrediction == "yes") == (o.Result == DispositionFalseAlarm) {
				out.FalseCorrect += o.Count
			}
		}
		if out.Matrix[o.RiskLevel] == nil {
			out.Matrix[o.RiskLevel] = map[string]int{}
		}
		out.Matrix[o.RiskLevel][o.Result] += o.Count
		out.ByPromptVersion[o.PromptVersion] += o.Count
		high, low := slices.Contains(aiHighRisk, o.RiskLevel), slices.Contains(aiLowRisk, o.RiskLevel)
		if !high && !low {
			continue
		}
		out.Comparable += o.Count
		fire := o.Result == DispositionRealFire
		if high == fire {
			out.Agreement += o.Count
		}
		if low && fire {
			out.MissedFires += o.Count
		}
	}
	if out.Comparable > 0 {
		out.AgreementRate = float64(out.Agreement) / float64(out.Comparable)
	}
	return out
}
