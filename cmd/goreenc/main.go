package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kronicd/goreenc/internal/config"
	"github.com/kronicd/goreenc/internal/encoder"
	"github.com/kronicd/goreenc/internal/logger"
	"github.com/kronicd/goreenc/internal/scanner"
	"github.com/kronicd/goreenc/internal/stats"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// Parse command line arguments
	cfg, err := parseArgs()
	if err != nil {
		return err
	}

	// Setup logger
	logLevel := logger.LevelInfo
	if cfg.Debug {
		logLevel = logger.LevelDebug
	} else if cfg.Verbose {
		logLevel = logger.LevelInfo
	}
	log := logger.New(logLevel)

	// Setup log file if requested
	if cfg.LogFile != "" {
		if err := log.SetLogFile(cfg.LogFile); err != nil {
			return fmt.Errorf("failed to open log file: %w", err)
		}
		defer log.Close()
	}

	// Print banner
	log.Info("goreenc - Go Video Reencoder")
	log.Info("========================")
	log.Info("")

	if cfg.DryRun {
		log.Info("⚠ DRY-RUN MODE - No files will be modified")
		log.Info("")
	}

	// Setup stats writer if requested
	var statsWriter *stats.Writer
	if cfg.StatsCSV != "" {
		statsWriter, err = stats.New(cfg.StatsCSV)
		if err != nil {
			return fmt.Errorf("failed to create stats file: %w", err)
		}
		defer statsWriter.Close()
	}

	// Resolution target (--4k / --8k)
	target := encoder.Target1080p
	switch cfg.Target {
	case "4k":
		target = encoder.Target4K
	case "8k":
		target = encoder.Target8K
	}

	// Create encoder
	encOpts := encoder.Options{
		DryRun:             cfg.DryRun,
		Delete:             cfg.Delete,
		Override:           cfg.Override,
		TempDir:            cfg.TempDir,
		IgnoreProcessed:    cfg.IgnoreProcessed,
		RetryFailed:        cfg.RetryFailed,
		UseAV1:             cfg.UseAV1,
		Target:             target,
		PreserveTimestamps: cfg.PreserveTimestamps,
		Quality:            cfg.Quality,
		Preset:             cfg.Preset,
		MinSavings:         cfg.MinSavings,
		Estimate:           cfg.Estimate,
		DropUnsupported:    cfg.DropUnsupported,
	}
	enc := encoder.New(log, encOpts)
	defer enc.Close()

	// Track stats
	var processed, replaced, encoded, discarded, skipped, failed int
	var totalSaved int64
	startTime := time.Now()

	// Scan for video files and process as they're found
	log.Info("Scanning and processing: %s", cfg.InputPath)
	log.Info("")

	scanOpts := scanner.ScanOptions{
		MinSizeMB: cfg.SizeThresholdMB,
		Override:  cfg.Override,
	}

	videoChan, errChan, stopScan := scanner.ScanStream(cfg.InputPath, scanOpts)
	defer stopScan()
	fileCount := 0

	for {
		select {
		case file, ok := <-videoChan:
			if !ok {
				// Channel closed, all files processed
				videoChan = nil
				continue
			}

			fileCount++
			log.Info("[%d] %s", fileCount, file.Path)

			result, err := enc.Encode(file.Path)
			if err != nil {
				log.Error("Failed to encode: %v", err)
				failed++
			} else {
				processed++

				switch result.Status {
				case "replaced":
					replaced++
					totalSaved += result.Saved
				case "discarded":
					discarded++
				case "skipped":
					skipped++
				case "encoded":
					encoded++
					totalSaved += result.Saved
				}
			}

			// Write to stats CSV
			if statsWriter != nil && result != nil {
				if err := statsWriter.WriteResult(result); err != nil {
					log.Warn("Failed to write stats: %v", err)
				}
			}

			log.Info("")

		case err := <-errChan:
			if err != nil {
				return fmt.Errorf("scan error: %w", err)
			}
		}

		// Exit when both channels are closed
		if videoChan == nil && len(errChan) == 0 {
			break
		}
	}

	if fileCount == 0 {
		log.Info("No video files found matching criteria")
		return nil
	}

	// Print summary
	elapsed := time.Since(startTime)
	log.Info("========================")
	log.Info("Summary:")
	log.Info("  Files processed: %d", processed)
	log.Info("  Files replaced:  %d", replaced)
	log.Info("  Files encoded:   %d (originals kept)", encoded)
	log.Info("  Files discarded: %d", discarded)
	log.Info("  Files skipped:   %d", skipped)
	log.Info("  Files failed:    %d", failed)
	log.Info("  Total saved:     %s", scanner.FormatSize(totalSaved))
	log.Info("  Time elapsed:    %s", elapsed.Round(time.Second))

	if cfg.StatsCSV != "" {
		log.Info("  Stats exported:  %s", cfg.StatsCSV)
	}

	return nil
}

func parseArgs() (*config.Config, error) {
	cfg := config.NewDefault()

	// Simple argument parsing (can be replaced with cobra later if needed)
	args := os.Args[1:]

	if len(args) == 0 {
		printUsage()
		os.Exit(0)
	}

	// Parse flags
	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch arg {
		case "-h", "--help":
			printUsage()
			os.Exit(0)
		case "-d", "--dry-run":
			cfg.DryRun = true
		case "-w", "--wetrun":
			cfg.DryRun = false
		case "-s", "--size-threshold":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--size-threshold requires a value")
			}
			i++
			v, err := strconv.ParseInt(args[i], 10, 64)
			if err != nil || v < 0 {
				return nil, fmt.Errorf("--size-threshold must be a non-negative number of MB: %s", args[i])
			}
			cfg.SizeThresholdMB = v
		case "-o", "--override":
			cfg.Override = true
		case "--delete":
			cfg.Delete = true
		case "--av1":
			cfg.UseAV1 = true
		case "--4k", "--8k":
			t := strings.TrimPrefix(arg, "--")
			if cfg.Target != "" && cfg.Target != t {
				return nil, fmt.Errorf("--4k and --8k can't be used together")
			}
			cfg.Target = t
		case "--quality":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--quality requires a value")
			}
			i++
			v, err := strconv.Atoi(args[i])
			if err != nil || v <= 0 {
				return nil, fmt.Errorf("--quality must be a positive number: %s", args[i])
			}
			cfg.Quality = v
		case "--preset":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--preset requires a value")
			}
			i++
			cfg.Preset = args[i]
		case "--min-savings":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--min-savings requires a value")
			}
			i++
			v, err := strconv.ParseFloat(strings.TrimSuffix(args[i], "%"), 64)
			if err != nil || v < 0 || v >= 100 {
				return nil, fmt.Errorf("--min-savings must be a percentage from 0 to 99: %s", args[i])
			}
			cfg.MinSavings = v
		case "--estimate":
			cfg.Estimate = true
		case "--drop-unsupported":
			cfg.DropUnsupported = true
		case "--preserve-timestamps":
			cfg.PreserveTimestamps = true
		case "--ignore-processed":
			cfg.IgnoreProcessed = true
		case "--retry-failed":
			cfg.RetryFailed = true
		case "--temp-dir":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--temp-dir requires a value")
			}
			i++
			cfg.TempDir = args[i]
		case "--stats-csv":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--stats-csv requires a value")
			}
			i++
			cfg.StatsCSV = args[i]
		case "-v", "--verbose":
			cfg.Verbose = true
		case "--debug":
			cfg.Debug = true
		case "--log":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--log requires a value")
			}
			i++
			cfg.LogFile = args[i]
		default:
			// Assume it's the input path
			if cfg.InputPath == "" {
				cfg.InputPath = arg
			} else {
				return nil, fmt.Errorf("unknown flag or multiple paths: %s", arg)
			}
		}
	}

	if cfg.InputPath == "" {
		return nil, fmt.Errorf("no input path specified")
	}

	return cfg, nil
}

func printUsage() {
	fmt.Println("goreenc - Go Video Reencoder")
	fmt.Println()
	fmt.Println("Usage: goreenc [flags] <path>")
	fmt.Println()
	fmt.Println("Flags:")
	fmt.Println("  -d, --dry-run              Show what would be processed (default)")
	fmt.Println("  -w, --wetrun               Actually perform encoding")
	fmt.Println("  -s, --size-threshold <MB>  Minimum file size in MB (default: 500)")
	fmt.Println("  -o, --override             Re-encode files already in the target codec (or AV1, in HEVC mode)")
	fmt.Println("      --delete               Replace original when the encode is smaller")
	fmt.Println("      --av1                  Use AV1 codec instead of HEVC")
	fmt.Println("      --4k                   Keep up to 4K, tuned for 4K TV streamers (default: fit to 1080p)")
	fmt.Println("      --8k                   Keep up to 8K, tuned for 8K TVs")
	fmt.Println("      --quality <crf>        Override CRF quality (e.g. 18–28; lower = better)")
	fmt.Println("      --preset <preset>      Override encoder preset (HEVC: slow, medium, fast...; AV1: -2 to 13)")
	fmt.Println("      --min-savings <pct>    Keep an encode only if it saves at least this % (default: 0)")
	fmt.Println("      --estimate             Estimate savings with sample encodes and skip files below --min-savings")
	fmt.Println("      --drop-unsupported     Drop streams MKV can't hold (e.g. timecode/data) instead of skipping the file")
	fmt.Println("      --preserve-timestamps  Preserve original file modification times")
	fmt.Println("      --ignore-processed     Ignore goreenc metadata (re-process success/discarded)")
	fmt.Println("      --retry-failed         Retry files that previously failed encoding")
	fmt.Println("      --temp-dir <dir>       Directory for temporary encode files (default: /tmp/goenc)")
	fmt.Println("      --stats-csv <file>     Output stats to CSV file")
	fmt.Println("      --log <file>           Log output to file (appends)")
	fmt.Println("  -v, --verbose              Verbose logging (currently the default level)")
	fmt.Println("      --debug                Debug logging")
	fmt.Println("  -h, --help                 Show this help")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  goreenc /media/videos                    # Dry-run scan")
	fmt.Println("  goreenc --wetrun /media/videos           # Actually encode")
	fmt.Println("  goreenc --wetrun --delete /media/videos  # Encode and replace originals")
	fmt.Println("  goreenc --wetrun --retry-failed /media   # Retry previously failed files")
}
