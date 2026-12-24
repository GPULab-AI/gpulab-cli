package commands

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/GPULab-AI/gpulab-cli/internal/api"
	"github.com/GPULab-AI/gpulab-cli/internal/output"
	"github.com/spf13/cobra"
)

func init() {
	lsCmd.Flags().StringVar(&lsStatus, "status", "", "Only these statuses (comma-separated), e.g. running,healthy")
	lsCmd.Flags().StringVar(&lsTemplate, "template", "", "Only containers from this template (id, UUID, or exact name)")
	lsCmd.Flags().StringVar(&lsOwner, "owner", "", "Only containers created by this user (me, email, or user id)")
	lsCmd.Flags().StringVar(&lsIdle, "idle", "", "Only containers whose GPUs were idle for this long (e.g. 7d, 24h)")
	rootCmd.AddCommand(lsCmd)
	rootCmd.AddCommand(renameCmd)
	rootCmd.AddCommand(inspectCmd)
	rootCmd.AddCommand(stopCmd)
	rootCmd.AddCommand(startCmd)
	rootCmd.AddCommand(restartCmd)
	rootCmd.AddCommand(redeployCmd)

	rmCmd.Flags().BoolVar(&forceDelete, "force", false, "Skip confirmation")
	rootCmd.AddCommand(rmCmd)

	containerAuthFlags.bind(containersAuthCmd)
	containersCmd.Flags().StringVar(&lsStatus, "status", "", "Only these statuses (comma-separated), e.g. running,healthy")
	containersCmd.Flags().StringVar(&lsTemplate, "template", "", "Only containers from this template (id, UUID, or exact name)")
	containersCmd.Flags().StringVar(&lsOwner, "owner", "", "Only containers created by this user (me, email, or user id)")
	containersCmd.Flags().StringVar(&lsIdle, "idle", "", "Only containers whose GPUs were idle for this long (e.g. 7d, 24h)")
	rootCmd.AddCommand(containersCmd)
	containersCmd.AddCommand(containersAuthCmd)
}

var forceDelete bool
var containerAuthFlags endpointAuthFlags

var (
	lsStatus   string
	lsTemplate string
	lsOwner    string
	lsIdle     string
)

var lsCmd = &cobra.Command{
	Use:     "ls",
	Aliases: []string{"list", "ps"},
	Short:   "List all containers",
	Long: `List containers in the current workspace.

Filters run on the server:
  --status running,healthy   one or more statuses
  --template NAME            template id, UUID, or exact name
  --owner me|EMAIL|ID        who created the container
  --idle 7d                  containers with GPUs that were not busy for the
                             whole period (GPU utilization sampled every 1-2
                             minutes). A container without samples for most of
                             the period, or none in the last 30 minutes, counts
                             as "not measured" and is never listed as idle.

LAST ACTIVE is the last time one of the container's GPUs was busy:
"never" means tracked but never busy, "-" means not tracked yet.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		client := requireAuth()

		idle := ""
		if lsIdle != "" {
			normalized, err := normalizeIdleWindow(lsIdle)
			if err != nil {
				return err
			}
			idle = normalized
		}

		containers, err := client.ListContainersFiltered(api.ContainerListFilter{
			Status:   strings.ToLower(strings.TrimSpace(lsStatus)),
			Template: strings.TrimSpace(lsTemplate),
			Owner:    strings.TrimSpace(lsOwner),
			Idle:     idle,
		})
		if err != nil {
			return err
		}

		format := getOutputFormat()

		switch format {
		case output.FormatJSON:
			output.PrintJSON(containers)
		case output.FormatQuiet:
			uuids := make([]string, len(containers))
			for i, c := range containers {
				uuids[i] = c.UUID
			}
			output.PrintQuiet(uuids)
		default:
			if len(containers) == 0 {
				fmt.Println("No containers found.")
				return nil
			}
			headers := []string{"UUID", "NAME", "STATUS", "TYPE", "GPUS", "HOST", "GPU UUIDS", "LAST ACTIVE", "CREATED"}
			rows := make([][]string, len(containers))
			for i, c := range containers {
				gpuInfo := "-"
				if c.GPUCount != nil && *c.GPUCount > 0 {
					gpuInfo = fmt.Sprintf("%d", *c.GPUCount)
					if len(c.GPUs) > 0 && c.GPUs[0].Type != nil {
						if gpuType, ok := c.GPUs[0].Type.(map[string]interface{}); ok {
							if name, ok := gpuType["gpu_name"].(string); ok {
								gpuInfo = name
							}
						}
					}
				}
				// Shorten UUID for display
				shortUUID := c.UUID
				if len(shortUUID) > 12 {
					shortUUID = shortUUID[:12]
				}
				created := c.CreatedAt
				if len(created) > 16 {
					created = created[:16] // YYYY-MM-DDTHH:MM
				}
				rows[i] = []string{
					shortUUID,
					c.ServerName,
					output.StatusColor(c.Status),
					c.Type,
					gpuInfo,
					dashIfEmpty(c.Host),
					shortGPUUUIDs(c.GPUs),
					lastActiveLabel(c),
					created,
				}
			}
			output.PrintTable(headers, rows)
		}
		return nil
	},
}

// normalizeIdleWindow turns "7d", "1d12h", "36h" or "90m" into the single-unit
// form the API accepts (Nd, Nh or Nm).
func normalizeIdleWindow(value string) (string, error) {
	d, err := output.ParseFlexibleDuration(value)
	if err != nil || d <= 0 {
		return "", fmt.Errorf("invalid --idle %q (use a duration such as 30m, 24h or 7d)", value)
	}
	if d < 10*time.Minute || d > 35*24*time.Hour {
		return "", fmt.Errorf("--idle must be between 10m and 35d")
	}
	switch {
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour))), nil
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d/time.Hour)), nil
	case d <= 9999*time.Minute:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute)/time.Minute)), nil
	default:
		// The API accepts at most 4 digits; past ~6.9 days, round to hours.
		return fmt.Sprintf("%dh", int(d.Round(time.Hour)/time.Hour)), nil
	}
}

func shortGPUUUIDs(gpus []api.GPU) string {
	if len(gpus) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(gpus))
	for _, gpu := range gpus {
		id := strings.TrimPrefix(gpu.GPUUuid, "GPU-")
		if len(id) > 8 {
			id = id[:8]
		}
		parts = append(parts, id)
	}
	return strings.Join(parts, ",")
}

func lastActiveLabel(c api.Container) string {
	if c.GPULastActiveAt != "" {
		return output.Age(c.GPULastActiveAt) + " ago"
	}
	if c.GPUUsageTrackedSince != "" {
		return "never"
	}
	return "-"
}

func dashIfEmpty(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

var renameCmd = &cobra.Command{
	Use:   "rename [UUID] [NAME]",
	Short: "Rename a container (no redeploy)",
	Long: `Change a container's display name. The container keeps running; nothing
is redeployed. UUID may be a full UUID or a unique prefix. To rename a
serverless endpoint, use 'gpulab serverless update ENDPOINT --name NAME'.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := requireAuth()

		name := strings.TrimSpace(args[1])
		if name == "" {
			return fmt.Errorf("the new name cannot be empty")
		}

		uuid, err := resolveContainerUUIDWithHint(client, args[0], func(endpoint, replica string) string {
			return fmt.Sprintf("gpulab serverless update %s --name %q", shortID(endpoint), name)
		})
		if err != nil {
			return err
		}

		container, err := client.RenameContainer(uuid, name)
		if err != nil {
			if api.IsNotFound(err) {
				return fmt.Errorf("rename failed: this GPULab backend does not support renaming containers yet (%w)", err)
			}
			return err
		}

		if flagJSON {
			output.PrintJSON(container)
			return nil
		}
		output.PrintSuccess(fmt.Sprintf("Container renamed: %s → %s", uuid[:min(12, len(uuid))], container.ServerName))
		return nil
	},
}

var inspectCmd = &cobra.Command{
	Use:   "inspect [UUID]",
	Short: "Show detailed container information",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := requireAuth()

		uuid, err := client.ResolveContainerUUID(args[0])
		if err != nil {
			return err
		}

		container, err := client.GetContainer(uuid)
		if err != nil {
			return err
		}

		if flagJSON {
			output.PrintJSON(container)
			return nil
		}

		fmt.Printf("UUID:          %s\n", container.UUID)
		fmt.Printf("Name:          %s\n", container.ServerName)
		fmt.Printf("Status:        %s\n", output.StatusColor(container.Status))
		fmt.Printf("Type:          %s\n", container.Type)
		if container.Memory != nil {
			fmt.Printf("Memory:        %d GB\n", *container.Memory)
		}
		if container.AllocatedCPUCores != nil {
			fmt.Printf("CPU Cores:     %d\n", *container.AllocatedCPUCores)
		}
		if container.OpenedPorts != nil && *container.OpenedPorts != "" {
			fmt.Printf("Ports:         %s\n", *container.OpenedPorts)
		}
		if container.VolumeMountPath != nil && *container.VolumeMountPath != "" {
			fmt.Printf("Volume:        %s\n", *container.VolumeMountPath)
		}
		if container.Command != nil && *container.Command != "" {
			fmt.Printf("Command:       %s\n", *container.Command)
		}
		if container.PublicURLs != nil && strings.TrimSpace(*container.PublicURLs) != "" {
			fmt.Printf("Public URLs:   %s\n", strings.TrimSpace(*container.PublicURLs))
		}
		if container.InternalURLs != nil && strings.TrimSpace(*container.InternalURLs) != "" {
			fmt.Printf("Internal URLs: %s\n", strings.TrimSpace(*container.InternalURLs))
		}
		if container.AuthMode != "" {
			fmt.Printf("Auth Mode:     %s\n", container.AuthMode)
		}

		if container.WebTerminal != nil {
			if wt, ok := container.WebTerminal.(map[string]interface{}); ok {
				if url, ok := wt["terminal_url"].(string); ok {
					fmt.Printf("Terminal:      %s\n", url)
				}
			}
		}

		// GPU info
		if len(container.GPUs) > 0 {
			fmt.Printf("\nGPUs:\n")
			for _, gpu := range container.GPUs {
				name := "Unknown"
				if gpu.Type != nil {
					if gpuType, ok := gpu.Type.(map[string]interface{}); ok {
						if n, ok := gpuType["gpu_name"].(string); ok {
							name = n
						}
					}
				}
				mem := ""
				if m, err := gpu.TotalMemory.Int64(); err == nil && m > 0 {
					mem = fmt.Sprintf(" (%d MB)", m)
				}
				fmt.Printf("  [%s] %s%s - %s\n", gpu.GPUIndex, name, mem, gpu.GPUStatus)
			}
		}

		// Template info
		if container.Template != nil {
			if tmpl, ok := container.Template.(map[string]interface{}); ok {
				fmt.Printf("\nTemplate:\n")
				if name, ok := tmpl["name"].(string); ok {
					fmt.Printf("  Name:      %s\n", name)
				}
				if image, ok := tmpl["docker_image"].(string); ok {
					fmt.Printf("  Image:     %s\n", image)
				}
			}
		}

		fmt.Printf("\nCreated:     %s\n", container.CreatedAt)
		fmt.Printf("Updated:     %s\n", container.UpdatedAt)

		return nil
	},
}

func containerActionCmd(use, short, action string) *cobra.Command {
	return &cobra.Command{
		Use:   use + " [UUID]",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client := requireAuth()

			uuid, err := resolveContainerUUIDWithHint(client, args[0], serverlessRestartSuggestion)
			if err != nil {
				return err
			}

			var actionErr error
			switch action {
			case "stop":
				actionErr = client.StopContainer(uuid)
			case "start":
				actionErr = client.StartContainer(uuid)
			case "restart":
				actionErr = client.RestartContainer(uuid)
			case "redeploy":
				actionErr = client.RedeployContainer(uuid)
			}

			if actionErr != nil {
				return actionErr
			}

			if flagJSON {
				output.PrintJSON(map[string]string{"status": "success", "action": action, "uuid": uuid})
			} else {
				pastTense := map[string]string{
					"stop": "stopped", "start": "started", "restart": "restarted", "redeploy": "redeployed",
				}[action]
				output.PrintSuccess(fmt.Sprintf("Container %s: %s", pastTense, uuid[:12]))
			}
			return nil
		},
	}
}

var stopCmd = containerActionCmd("stop", "Stop a running container", "stop")
var startCmd = containerActionCmd("start", "Start a stopped container", "start")
var restartCmd = containerActionCmd("restart", "Restart a container", "restart")
var redeployCmd = containerActionCmd("redeploy", "Redeploy a container", "redeploy")

var rmCmd = &cobra.Command{
	Use:     "rm [UUID]",
	Aliases: []string{"delete", "remove"},
	Short:   "Delete a container",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client := requireAuth()

		uuid, err := client.ResolveContainerUUID(args[0])
		if err != nil {
			return err
		}

		if !forceDelete {
			fmt.Printf("Delete container %s? [y/N] ", uuid[:12])
			var confirm string
			fmt.Scanln(&confirm)
			if strings.ToLower(confirm) != "y" {
				fmt.Println("Cancelled.")
				return nil
			}
		}

		if err := client.DeleteContainer(uuid); err != nil {
			return err
		}

		if flagJSON {
			output.PrintJSON(map[string]string{"status": "success", "action": "deleted", "uuid": uuid})
		} else {
			output.PrintSuccess(fmt.Sprintf("Container deleted: %s", uuid[:12]))
		}
		return nil
	},
}

var containersCmd = &cobra.Command{
	Use:     "containers",
	Aliases: []string{"container"},
	Short:   "Manage GPU containers",
	Long: `Manage GPU containers and their endpoint authentication settings.

Running 'gpulab containers' with no subcommand lists all containers (same as 'gpulab ls').`,
	Args: cobra.NoArgs,
	RunE: lsCmd.RunE,
}

var containersAuthCmd = &cobra.Command{
	Use:   "auth [UUID]",
	Short: "View or update endpoint token authentication for a container",
	Long: `View or update X-GPULab-Token authentication for a container's public endpoints.

Without --mode or --rotate, displays the current auth mode, header, token, and
a ready-to-copy curl example. Pass --mode and/or --rotate to update settings.

Examples:
  gpulab containers auth abc12345
  TOKEN=$(gpulab containers auth abc12345 --token-only)
  gpulab containers auth abc12345 --mode enforce
  gpulab containers auth abc12345 --rotate --grace 600`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		req, isUpdate, err := buildEndpointAuthRequest(cmd, containerAuthFlags, flagJSON)
		if err != nil {
			return err
		}

		client := requireAuth()
		uuid, err := resolveContainerUUIDWithHint(client, args[0], func(endpoint, replica string) string {
			return "gpulab serverless auth " + shortID(endpoint)
		})
		if err != nil {
			return err
		}

		var info *api.EndpointAuthInfo
		if isUpdate {
			info, err = client.UpdateContainerAuth(uuid, req)
		} else {
			info, err = client.GetContainerAuth(uuid)
		}
		if err != nil {
			return err
		}

		exampleURL := ""
		if !flagJSON && !containerAuthFlags.tokenOnly && info.AccessToken != "" {
			exampleURL = firstContainerPublicURL(client, uuid)
		}

		return renderEndpointAuth(
			os.Stdout,
			os.Stderr,
			info,
			"container",
			uuid,
			exampleURL,
			isUpdate,
			containerAuthFlags.grace,
			containerAuthFlags.tokenOnly,
			flagJSON,
		)
	},
}
