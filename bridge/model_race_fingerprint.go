package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Ikaleio/dubias/sdk/go"
)

type modelRaceDetector interface {
	Analyze([]lmfpd.Output, bool) (*lmfpd.Analysis, error)
}

type modelRaceReference struct {
	detector   modelRaceDetector
	modelCount int
}

type modelRaceFingerprintStatus struct {
	State      string `json:"state"`
	ModelCount int    `json:"model_count,omitempty"`
}

func modelRaceFingerprintOptions() (lmfpd.LoadOptions, error) {
	if dir := os.Getenv("AGENT_HARBOR_LMFPD_DATA_DIR"); dir != "" {
		path, err := filepath.Abs(dir)
		return lmfpd.LoadOptions{Sources: []string{path}}, err
	}
	root, err := bridgeHome()
	return lmfpd.LoadOptions{Cache: filepath.Join(root, "lmfpd", "data.bin")}, err
}

func (m *modelRace) loadFingerprintReference(parent context.Context) (modelRaceReference, error) {
	options, err := modelRaceFingerprintOptions()
	if err != nil {
		return modelRaceReference{}, fmt.Errorf("lmfpd reference data: %w", err)
	}
	if options.Cache != "" {
		if err := ensureHome(filepath.Dir(options.Cache)); err != nil {
			return modelRaceReference{}, fmt.Errorf("lmfpd reference cache: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	detector, err := m.loadDetector(ctx, options)
	if err != nil {
		if options.Cache == "" {
			return modelRaceReference{}, fmt.Errorf("lmfpd: cannot load AGENT_HARBOR_LMFPD_DATA_DIR: %w", err)
		}
		return modelRaceReference{}, fmt.Errorf("lmfpd reference data unavailable: %w. The first download requires internet access or AGENT_HARBOR_LMFPD_DATA_DIR", err)
	}
	return modelRaceReference{detector: detector, modelCount: raceFingerprintStatus(options).ModelCount}, nil
}

func raceFingerprintStatus(options lmfpd.LoadOptions) modelRaceFingerprintStatus {
	status := modelRaceFingerprintStatus{State: "download_required"}
	path := options.Cache
	if path == "" {
		status.State = "unavailable"
		dir := options.Sources[0]
		info, err := os.Stat(filepath.Join(dir, "shared_detector.bin"))
		if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
			return status
		}
		path = filepath.Join(dir, "unified_bank.json")
	}
	file, err := os.Open(path)
	if err != nil {
		return status
	}
	defer file.Close()
	var manifest io.Reader = file
	if options.Cache != "" {
		// lmfpd v0.2.2 stores a little-endian manifest length, bundle.json, then the detector.
		var size uint32
		if binary.Read(file, binary.LittleEndian, &size) != nil {
			return status
		}
		info, err := file.Stat()
		if err != nil || size == 0 || info.Size() <= 4+int64(size) {
			return status
		}
		manifest = io.LimitReader(file, int64(size))
	}
	var bank struct{ Models []struct{} }
	if json.NewDecoder(manifest).Decode(&bank) == nil && len(bank.Models) > 0 {
		status.State = "cached"
		if options.Cache == "" {
			status.State = "local"
		}
		status.ModelCount = len(bank.Models)
	}
	return status
}

func (ref modelRaceReference) analyze(samples []lmfpd.Output) (string, string, error) {
	analysis, err := ref.detector.Analyze(samples, false)
	if err != nil {
		return "", "", fmt.Errorf("lmfpd analysis: %w", err)
	}
	count := len(analysis.Results)
	if count == 0 {
		count = ref.modelCount
	}
	reference := "lmfpd"
	if count > 0 {
		reference += fmt.Sprintf(" · %d reference models", count)
	}
	reference += fmt.Sprintf(" · %d/%d valid samples", analysis.UsedOutputs, len(samples))
	name := analysis.PredictionName
	if name == "" {
		name = analysis.Prediction
	}
	name = modelRaceText(name)
	switch analysis.Decision {
	case "scored":
		confidence := "confidence unavailable"
		if analysis.Probability != nil {
			confidence = fmt.Sprintf("%.1f%% reference confidence", *analysis.Probability*100)
		}
		return "Candidate · " + name + " · " + confidence, reference, nil
	case "partial":
		return "Unknown · insufficient valid samples", reference + " · partial candidate " + name, nil
	default:
		return "Unknown · " + modelRaceText(analysis.Evidence.Label), reference, nil
	}
}
