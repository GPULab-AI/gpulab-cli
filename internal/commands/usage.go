package commands

import (
	"fmt"
	"strings"

	"github.com/GPULab-AI/gpulab-cli/internal/output"
	"github.com/spf13/cobra"
)

var usageDays int

func init() {
	usageCmd.Flags().IntVar(&usageDays, "days", 7, "How many days of history to show (1-35)")
	rootCmd.AddCommand(usageCmd)
}

var usageCmd = &cobra.Command{
	Use:   "usage [UUID]",
	Short: "Show GPU usage history for a container",
	Long: `Show how busy a container's GPUs were, hour by hour.

GPU utilization is sampled at each host heartbeat (every 1-2 minutes).
A sample counts as active when a GPU is at or above the active threshold.
Short bursts between samples can be missed; over days, real use shows.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := requireAuth()

		if usageDays < 1 || usageDays > 35 {
			return fmt.Errorf("--days must be between 1 and 35")
		}

		uuid, err := resolveContainerUUIDWithHint(client, args[0], func(endpoint, replica string) string {
			return "gpulab serverless inspect " + shortID(endpoint)
		})
		if err != nil {
			return err
		}

		usage, err := client.GetContainerUsage(uuid, usageDays)
		if err != nil {
			return err
		}

		if flagJSON {
			output.PrintJSON(usage)
			return nil
		}

		fmt.Printf("Container:     %s (%s)\n", usage.Name, usage.UUID)
		fmt.Printf("Status:        %s\n", output.StatusColor(usage.Status))
		if usage.GPUUsageTrackedSince == "" {
			fmt.Println("Tracked since: not tracked yet (the host agent has not reported GPU utilization for this container)")
			return nil
		}
		fmt.Printf("Tracked since: %s\n", output.FormatTimeFull(usage.GPUUsageTrackedSince))
		if usage.GPULastActiveAt != "" {
			fmt.Printf("Last active:   %s (%s ago)\n", output.FormatTimeFull(usage.GPULastActiveAt), output.Age(usage.GPULastActiveAt))
		} else {
			fmt.Println("Last active:   never (no sample at or above the threshold)")
		}
		if usage.GPULastSampledAt != "" {
			fmt.Printf("Last sample:   %s ago\n", output.Age(usage.GPULastSampledAt))
		}
		fmt.Printf("Window:        last %d days, active = GPU util >= %d%%\n", usage.Days, usage.ActiveThresholdPercent)

		s := usage.Summary
		if s.Samples == 0 {
			fmt.Println("No samples in this window.")
			return nil
		}
		fmt.Printf("Samples:       %d (%d active, %s)\n", s.Samples, s.ActiveSamples, percent(s.ActivePercent))
		fmt.Printf("GPU util:      avg %s, max %s\n", percent(s.AvgUtilPercent), intPercent(s.MaxUtilPercent))
		if s.MaxMemUsedMB != nil {
			fmt.Printf("GPU memory:    max %d MiB\n", *s.MaxMemUsedMB)
		}
		fmt.Println()

		rows := make([][]string, 0, len(usage.Hours))
		for _, hour := range usage.Hours {
			rows = append(rows, []string{
				output.FormatTime(hour.HourStart),
				fmt.Sprintf("%d/%d", hour.ActiveSamples, hour.Samples),
				fmt.Sprintf("%.0f%%", hour.AvgUtilPercent),
				fmt.Sprintf("%d%%", hour.MaxUtilPercent),
				fmt.Sprintf("%d", hour.MaxMemUsedMB),
				utilBar(hour.AvgUtilPercent),
			})
		}
		output.PrintTable([]string{"HOUR", "ACTIVE", "AVG", "MAX", "MEM MiB", ""}, rows)
		return nil
	},
}

func percent(value *float64) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", *value)
}

func intPercent(value *int) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprintf("%d%%", *value)
}

func utilBar(avg float64) string {
	width := int(avg/10 + 0.5)
	if width > 10 {
		width = 10
	}
	if width < 0 {
		width = 0
	}
	return strings.Repeat("█", width)
}
