package laya

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/storm-software/mindctl/internal/classifier"
	"github.com/storm-software/mindctl/internal/domain"
)

type request struct {
	SchemaVersion string           `json:"schema_version"`
	State         classifier.Input `json:"state"`
	// Questions limits the answers; the sidecar answers every one when empty.
	Questions []string `json:"questions,omitempty"`
}

type response struct {
	SchemaVersion string `json:"schema_version"`
	Classifier    struct {
		Name       string `json:"name"`
		Repository string `json:"repository"`
		Revision   string `json:"revision"`
		Variant    string `json:"variant"`
	} `json:"classifier"`
	Answers map[string]answer `json:"answers"`
}

type answer struct {
	Type          string              `json:"type"`
	Choice        string              `json:"choice"`
	Probabilities map[string]*float64 `json:"probabilities"`
	Confidence    *float64            `json:"confidence"`
	Score         *float64            `json:"score"`
	Legend        map[string]string   `json:"legend"`
	Noul          *float64            `json:"noul"`
}

// parseJudgment requires all six answers unless tierOnly allows the tier alone.
func parseJudgment(body []byte, tierOnly bool) (domain.ClassifierJudgment, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var wire response
	if decoder.Decode(&wire) != nil || decoder.Decode(&struct{}{}) != io.EOF || wire.SchemaVersion != schemaVersion || wire.Classifier.Name != "laya" || wire.Classifier.Repository != "convaiinnovations/laya" || strings.TrimSpace(wire.Classifier.Revision) == "" || wire.Classifier.Variant != "typed-decisions" {
		return domain.ClassifierJudgment{}, classifier.ErrUnavailable
	}
	tier := wire.Answers["minimum_tier"]
	if !validChoice(tier, tierKeys()) {
		return domain.ClassifierJudgment{}, classifier.ErrUnavailable
	}
	judgment := domain.ClassifierJudgment{TierConfidence: *tier.Confidence, TierProbabilities: make(map[domain.Tier]float64, len(tier.Probabilities)), TaskType: domain.TaskUnknown, Classifier: "laya", ResolvedModel: wire.Classifier.Repository + "/" + wire.Classifier.Variant, ModelRevision: wire.Classifier.Revision}
	for key, value := range tier.Probabilities {
		parsed, _ := domain.ParseTier(key)
		judgment.TierProbabilities[parsed] = *value
	}
	judgment.MinimumTier = tierFromMean(judgment.TierProbabilities)
	if tierOnly && len(wire.Answers) == 1 {
		return judgment, nil
	}
	task := wire.Answers["task_type"]
	reasoning, coding, risk := wire.Answers["reasoning_required"], wire.Answers["coding_required"], wire.Answers["blast_radius"]
	noul := wire.Answers["underspecified"]
	if len(wire.Answers) != 6 || !validChoice(task, taskKeys()) || !validScore(reasoning, 6) || !validScore(coding, 6) || !validScore(risk, 4) || noul.Type != "noul" || !inRange(noul.Noul, 1) {
		return domain.ClassifierJudgment{}, classifier.ErrUnavailable
	}
	judgment.TaskType, judgment.TaskTypeConfidence = domain.TaskType(task.Choice), *task.Confidence
	judgment.TaskTypeProbabilities = make(map[domain.TaskType]float64, len(task.Probabilities))
	for key, value := range task.Probabilities {
		judgment.TaskTypeProbabilities[domain.TaskType(key)] = *value
	}
	judgment.ReasoningScore, judgment.ReasoningConfidence = *reasoning.Score, *reasoning.Confidence
	judgment.CodingScore, judgment.CodingConfidence = *coding.Score, *coding.Confidence
	judgment.BlastRadius, judgment.BlastRadiusConfidence = *risk.Score, *risk.Confidence
	judgment.Underspecified = *noul.Noul
	return judgment, nil
}

// tierFromMean picks a tier from the mean of the tier probabilities. The model
// spreads its probability so evenly that its top choice says little, but its
// mean ranks requests by difficulty.
//
// The cutoffs belong to the pinned model revision; evals/classifier/run.py
// prints them. It also suggests cutoffs for T5 and T6, which stay unused until
// they are checked against real requests.
func tierFromMean(probabilities map[domain.Tier]float64) domain.Tier {
	mean, sum := 0.0, 0.0
	for tier, probability := range probabilities {
		mean += float64(tier) * probability
		sum += probability
	}
	switch mean /= sum; {
	case mean < 2.302:
		return domain.T1
	case mean < 2.433:
		return domain.T2
	case mean < 2.725:
		return domain.T3
	default:
		return domain.T4
	}
}

func tierKeys() map[string]bool {
	keys := make(map[string]bool, 7)
	for tier := domain.T0; tier <= domain.T6; tier++ {
		keys[tier.String()] = true
	}
	return keys
}

func taskKeys() map[string]bool {
	return map[string]bool{"unknown": true, "extraction": true, "classification": true, "generation": true, "reasoning": true, "coding": true, "tool_use": true, "multimodal": true}
}

func validChoice(value answer, keys map[string]bool) bool {
	return value.Type == "choice" && keys[value.Choice] && inRange(value.Confidence, 1) && value.Probabilities[value.Choice] != nil && validDistribution(value.Probabilities, keys)
}

func validScore(value answer, maximum float64) bool {
	keys := make(map[string]bool, int(maximum)+1)
	for index := 0; float64(index) <= maximum; index++ {
		key := strconv.Itoa(index)
		keys[key] = true
		if strings.TrimSpace(value.Legend[key]) == "" {
			return false
		}
	}
	return value.Type == "score" && inRange(value.Score, maximum) && inRange(value.Confidence, 1) && len(value.Legend) == len(keys) && validDistribution(value.Probabilities, keys)
}

func validDistribution(values map[string]*float64, keys map[string]bool) bool {
	if len(values) != len(keys) {
		return false
	}
	sum := 0.0
	for key, value := range values {
		if !keys[key] || !inRange(value, 1) {
			return false
		}
		sum += *value
	}
	return math.Abs(sum-1) <= 1e-3
}

func inRange(value *float64, maximum float64) bool {
	return value != nil && !math.IsNaN(*value) && !math.IsInf(*value, 0) && *value >= 0 && *value <= maximum
}
