package cli_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dioad/cli"
)

func TestCheckFlagUsage_ReportsEachDefect(t *testing.T) {
	t.Parallel()
	root := &cobra.Command{Use: "app"}
	root.PersistentFlags().String("persistent", "", "")
	root.Flags().String("repeated", "x", "a setting (default x)")
	root.Flags().Int("colon", 2, "a setting (default: 2)")
	root.Flags().String("computed", "", "a setting (default the hostname)")
	root.Flags().String("good", "x", "a setting")
	root.Flags().String("hidden", "", "")
	require.NoError(t, root.Flags().MarkHidden("hidden"))
	child := &cobra.Command{Use: "child", Run: func(*cobra.Command, []string) {}}
	child.Flags().String("bare", "", "")
	root.AddCommand(child)

	want := []string{
		"app --colon: usage text gives a default that --help already prints",
		"app --persistent: no usage text",
		"app --repeated: usage text gives a default that --help already prints",
		"app child --bare: no usage text",
	}
	assert.Equal(t, want, cli.CheckFlagUsage(root))

	// Running a command merges its parents' flags into it; they are still
	// reported once.
	root.SetArgs([]string{"child"})
	require.NoError(t, root.Execute())
	assert.Equal(t, want, cli.CheckFlagUsage(root))
}

func TestCheckFlagUsage_SkipsExemptPrefixes(t *testing.T) {
	t.Parallel()
	root := &cobra.Command{Use: "app"}
	root.Flags().String("tls-cert", "", "")
	root.Flags().String("auth-token", "", "")
	root.Flags().String("name", "", "")

	got := cli.CheckFlagUsage(root, cli.WithExemptFlagPrefixes("tls-", "auth-"))

	assert.Equal(t, []string{"app --name: no usage text"}, got)
}

func TestCheckFlagUsage_AcceptsTheFlagsThisPackageAdds(t *testing.T) {
	t.Parallel()
	set, err := cli.NewPresetSet(cli.Preset{Name: "dev", Summary: "local development", Shorthand: "dev"})
	require.NoError(t, err)
	root := cli.NewCommand(&cobra.Command{Use: "app"}, func(context.Context, *cli.CommonConfig) error { return nil },
		&cli.CommonConfig{}, cli.WithConfigFlag("app.yaml"), cli.WithPresets(set))
	root.AddCommand(cli.NewConfigCommand("app", newSecretConfig,
		cli.WithConfigEnvPrefix("app"), cli.WithConfigPresets(set)))

	assert.Empty(t, cli.CheckFlagUsage(root))
}

func ExampleCheckFlagUsage() {
	root := &cobra.Command{Use: "app"}
	root.Flags().String("name", "", "")
	root.Flags().Int("workers", 4, "number of workers (default 4)")

	for _, problem := range cli.CheckFlagUsage(root) {
		fmt.Println(problem)
	}
	// Output:
	// app --name: no usage text
	// app --workers: usage text gives a default that --help already prints
}
