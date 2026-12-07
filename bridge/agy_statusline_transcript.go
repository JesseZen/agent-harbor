package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const agyTranscriptMaxScanBytes = 16 << 20

type agyTranscriptUsageTotals struct {
	EvalInputTokens int64
	CacheReadTokens int64
	Size            int64
	MtimeNs         int64
	Valid           bool
}

// computeAGYDualCache computes both single-turn cache metrics and session-cumulative
// (overall) cache hit rate. It never writes transcript paths or message contents to disk.
func computeAGYDualCache(in agyStatusLineInput, prev *agyStatusSnapshot, convID string) agyCacheSnapshot {
	res := computeAGYSingleTurnCache(in)

	// 1. Prefer exact step-deduplicated scan of the conversation's transcript.jsonl
	// when agy provides a valid regular file under a .gemini brain directory.
	if totals, ok := scanAGYTranscriptCacheTotals(in.TranscriptPath, convID, prev); ok {
		res.TranscriptSize = totals.Size
		res.TranscriptMtimeNs = totals.MtimeNs
		res.TotalEvalInputTokens = totals.EvalInputTokens
		res.TotalCacheReadTokens = totals.CacheReadTokens
		if totals.EvalInputTokens > 0 && totals.CacheReadTokens >= 0 && totals.CacheReadTokens <= totals.EvalInputTokens {
			rate := clampFloat(float64(totals.CacheReadTokens)/float64(totals.EvalInputTokens)*100.0, 0, 100)
			res.OverallAvailable = true
			res.OverallHitRatePercent = &rate
			return res
		}
	}

	// 2. Fallback: step-deduplicated accumulation from statusLine payloads in our 0600 snapshot.
	var prevEvalIn, prevCacheRead int64
	var prevStepKey string
	if prev != nil && prev.ConversationID != "" && prev.ConversationID == convID {
		prevEvalIn = prev.Cache.TotalEvalInputTokens
		prevCacheRead = prev.Cache.TotalCacheReadTokens
		prevStepKey = prev.Cache.LastAccumulatedStepKey
	}

	stepIn, stepRead, stepKey, stepValid := extractSettleableAGYStepUsage(in, convID)
	if stepValid {
		if stepKey != "" && stepKey != prevStepKey {
			prevEvalIn += stepIn
			prevCacheRead += stepRead
			prevStepKey = stepKey
		} else if prevEvalIn == 0 && stepKey == "" {
			prevEvalIn = stepIn
			prevCacheRead = stepRead
		}
	}

	res.TotalEvalInputTokens = prevEvalIn
	res.TotalCacheReadTokens = prevCacheRead
	res.LastAccumulatedStepKey = prevStepKey

	if prevEvalIn > 0 && prevCacheRead >= 0 && prevCacheRead <= prevEvalIn {
		rate := clampFloat(float64(prevCacheRead)/float64(prevEvalIn)*100.0, 0, 100)
		res.OverallAvailable = true
		res.OverallHitRatePercent = &rate
	} else {
		res.OverallUnavailableReason = res.UnavailableReason
	}
	return res
}

func extractSettleableAGYStepUsage(in agyStatusLineInput, convID string) (evalInput, cacheRead int64, stepKey string, ok bool) {
	if in.ContextWindow == nil || in.ContextWindow.CurrentUsage == nil {
		return 0, 0, "", false
	}
	if in.Model == nil || !isVerifiedAGYCacheModel(in.Model.ID, in.Model.DisplayName) {
		return 0, 0, "", false
	}
	if isBusyAGYAgentState(in.AgentState) {
		return 0, 0, "", false
	}
	u := in.ContextWindow.CurrentUsage
	if u.InputTokens < 0 || u.CacheCreationInputTokens < 0 || u.CacheReadInputTokens < 0 {
		return 0, 0, "", false
	}
	// Include cache_creation_input_tokens in overall denominator (token-weighted total input).
	totalStepInput := u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
	if totalStepInput <= 0 {
		return 0, 0, "", false
	}
	totIn := in.ContextWindow.TotalInputTokens
	var totOut int64
	if in.ContextWindow.TotalOutputTokens != nil {
		totOut = *in.ContextWindow.TotalOutputTokens
	}
	if totIn > 0 || totOut > 0 {
		stepKey = fmt.Sprintf("%s:%d:%d:%d:%d", convID, totIn, totOut, totalStepInput, u.CacheReadInputTokens)
	} else {
		stepKey = fmt.Sprintf("%s:single:%d:%d:%d", convID, u.InputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens)
	}
	return totalStepInput, u.CacheReadInputTokens, stepKey, true
}

func scanAGYTranscriptCacheTotals(rawPath, convID string, prev *agyStatusSnapshot) (agyTranscriptUsageTotals, bool) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || !filepath.IsAbs(rawPath) || filepath.Base(rawPath) != "transcript.jsonl" {
		return agyTranscriptUsageTotals{}, false
	}
	resolved, err := filepath.EvalSymlinks(rawPath)
	if err != nil || filepath.Base(resolved) != "transcript.jsonl" {
		return agyTranscriptUsageTotals{}, false
	}
	// Require path inside a brain/<id> directory, preventing arbitrary host file reads.
	slashPath := filepath.ToSlash(resolved)
	if !strings.Contains(slashPath, "/brain/") {
		return agyTranscriptUsageTotals{}, false
	}
	if convID != "" && !strings.Contains(slashPath, "/brain/"+convID+"/") {
		return agyTranscriptUsageTotals{}, false
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > agyTranscriptMaxScanBytes {
		return agyTranscriptUsageTotals{}, false
	}
	mtimeNs := info.ModTime().UnixNano()
	if prev != nil &&
		prev.ConversationID == convID &&
		prev.Cache.TranscriptSize == info.Size() &&
		prev.Cache.TranscriptMtimeNs == mtimeNs &&
		prev.Cache.TotalEvalInputTokens > 0 {
		return agyTranscriptUsageTotals{
			EvalInputTokens: prev.Cache.TotalEvalInputTokens,
			CacheReadTokens: prev.Cache.TotalCacheReadTokens,
			Size:            info.Size(),
			MtimeNs:         mtimeNs,
			Valid:           true,
		}, true
	}

	f, err := os.Open(resolved)
	if err != nil {
		return agyTranscriptUsageTotals{}, false
	}
	defer f.Close()

	type stepSample struct {
		inp       int64
		cWrite    int64
		evalIn    int64
		cacheRead int64
		out       int64
		total     int64
		streaming bool
	}
	byKey := map[string]stepSample{}
	stepSeq := map[int]int{}
	var order []string

	sc := bufio.NewScanner(io.LimitReader(f, agyTranscriptMaxScanBytes))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	lineIdx := 0
	for sc.Scan() {
		lineIdx++
		line := bytes.TrimSpace(sc.Bytes())
		line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		if len(line) == 0 {
			continue
		}
		if !bytes.Contains(line, []byte("input_tokens")) &&
			!bytes.Contains(line, []byte("inputTokens")) &&
			!bytes.Contains(line, []byte("cache_read")) &&
			!bytes.Contains(line, []byte("cacheRead")) {
			continue
		}
		var ev struct {
			ID         string `json:"id"`
			CallID     string `json:"call_id"`
			CallIDAlt  string `json:"callId"`
			ResponseID string `json:"response_id"`
			RespIDAlt  string `json:"responseId"`
			Status     string `json:"status"`
			StepIndex  *int   `json:"step_index"`
			StepIdxAlt *int   `json:"stepIndex"`
			Model      string `json:"model"`
			ModelID    string `json:"modelId"`
			Error      any    `json:"error"`
			Input      *int64 `json:"input_tokens"`
			Output     *int64 `json:"output_tokens"`
			CacheRead  *int64 `json:"cache_read_tokens"`
			CacheRead2 *int64 `json:"cache_read_input_tokens"`
			CacheWrite *int64 `json:"cache_creation_input_tokens"`
			CacheWr2   *int64 `json:"cache_write_tokens"`
			ChatModel  *struct {
				ResponseID       string `json:"responseId"`
				CallID           string `json:"callId"`
				Model            string `json:"model"`
				ModelID          string `json:"modelId"`
				ModelDisplayName string `json:"modelDisplayName"`
				Usage            *struct {
					ResponseID               string `json:"responseId"`
					CallID                   string `json:"callId"`
					InputTokens              *int64 `json:"inputTokens"`
					OutputTokens             *int64 `json:"outputTokens"`
					CacheReadTokens          *int64 `json:"cacheReadTokens"`
					CacheCreationInputTokens *int64 `json:"cacheCreationInputTokens"`
					CacheWriteTokens         *int64 `json:"cacheWriteTokens"`
				} `json:"usage"`
			} `json:"chatModel"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Error != nil {
			continue
		}
		modelName := ev.Model
		modelID := ev.ModelID
		if ev.ChatModel != nil {
			if ev.ChatModel.ModelDisplayName != "" {
				modelName = ev.ChatModel.ModelDisplayName
			} else if ev.ChatModel.Model != "" {
				modelName = ev.ChatModel.Model
			}
			if ev.ChatModel.ModelID != "" {
				modelID = ev.ChatModel.ModelID
			}
		}
		if (modelName != "" || modelID != "") && !isVerifiedAGYCacheModel(modelID, modelName) {
			continue
		}

		var inp, outp, cRead, cWrite int64
		hasFields := false
		if ev.Input != nil || ev.CacheRead != nil || ev.CacheRead2 != nil {
			hasFields = true
			if ev.Input != nil {
				inp = *ev.Input
			}
			if ev.Output != nil {
				outp = *ev.Output
			}
			if ev.CacheRead != nil {
				cRead = *ev.CacheRead
			} else if ev.CacheRead2 != nil {
				cRead = *ev.CacheRead2
			}
			if ev.CacheWrite != nil {
				cWrite = *ev.CacheWrite
			} else if ev.CacheWr2 != nil {
				cWrite = *ev.CacheWr2
			}
		} else if ev.ChatModel != nil && ev.ChatModel.Usage != nil {
			u := ev.ChatModel.Usage
			if u.InputTokens != nil || u.CacheReadTokens != nil {
				hasFields = true
				if u.InputTokens != nil {
					inp = *u.InputTokens
				}
				if u.OutputTokens != nil {
					outp = *u.OutputTokens
				}
				if u.CacheReadTokens != nil {
					cRead = *u.CacheReadTokens
				}
				if u.CacheCreationInputTokens != nil {
					cWrite = *u.CacheCreationInputTokens
				} else if u.CacheWriteTokens != nil {
					cWrite = *u.CacheWriteTokens
				}
			}
		}
		if !hasFields || inp < 0 || cRead < 0 || cWrite < 0 || outp < 0 {
			continue
		}
		evalIn := inp + cWrite + cRead
		tot := evalIn + outp
		if evalIn <= 0 {
			continue
		}

		explicitID := firstNonEmptyTrimmed(
			ev.ResponseID, ev.RespIDAlt, ev.CallID, ev.CallIDAlt,
			func() string {
				if ev.ChatModel == nil {
					return ""
				}
				if ev.ChatModel.Usage != nil {
					if id := firstNonEmptyTrimmed(ev.ChatModel.Usage.ResponseID, ev.ChatModel.Usage.CallID); id != "" {
						return id
					}
				}
				return firstNonEmptyTrimmed(ev.ChatModel.ResponseID, ev.ChatModel.CallID)
			}(),
			ev.ID,
		)
		streaming := strings.EqualFold(strings.TrimSpace(ev.Status), "RUNNING") || strings.EqualFold(strings.TrimSpace(ev.Status), "streaming")
		sample := stepSample{inp: inp, cWrite: cWrite, evalIn: evalIn, cacheRead: cRead, out: outp, total: tot, streaming: streaming}

		stepNum := -1
		if ev.StepIndex != nil && *ev.StepIndex >= 0 {
			stepNum = *ev.StepIndex
		} else if ev.StepIdxAlt != nil && *ev.StepIdxAlt >= 0 {
			stepNum = *ev.StepIdxAlt
		}

		key := ""
		if explicitID != "" {
			key = "id:" + explicitID
		} else if stepNum >= 0 {
			occ := stepSeq[stepNum]
			if occ == 0 {
				stepSeq[stepNum] = 1
				key = fmt.Sprintf("step:%d#1", stepNum)
			} else {
				curKey := fmt.Sprintf("step:%d#%d", stepNum, occ)
				prevS := byKey[curKey]
				// Merge onto the active step slot only if it was streaming or is a monotonic output update
				// of the same prompt; rewind/edit/resend at the same stepIndex gets a new @occ slot.
				if prevS.streaming || (prevS.inp == inp && prevS.cWrite == cWrite && prevS.cacheRead == cRead && outp >= prevS.out) {
					key = curKey
				} else {
					occ++
					stepSeq[stepNum] = occ
					key = fmt.Sprintf("step:%d#%d", stepNum, occ)
				}
			}
		} else {
			key = fmt.Sprintf("line:%d", lineIdx)
		}

		if existing, exists := byKey[key]; exists {
			if tot > existing.total || (tot == existing.total && outp >= existing.out) || (existing.streaming && !streaming) {
				byKey[key] = sample
			}
		} else {
			byKey[key] = sample
			order = append(order, key)
		}
	}

	if len(order) == 0 {
		return agyTranscriptUsageTotals{}, false
	}
	var sumEvalIn, sumCacheRead int64
	for _, k := range order {
		s := byKey[k]
		sumEvalIn += s.evalIn
		sumCacheRead += s.cacheRead
	}
	if sumEvalIn <= 0 {
		return agyTranscriptUsageTotals{}, false
	}
	return agyTranscriptUsageTotals{
		EvalInputTokens: sumEvalIn,
		CacheReadTokens: sumCacheRead,
		Size:            info.Size(),
		MtimeNs:         mtimeNs,
		Valid:           true,
	}, true
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
