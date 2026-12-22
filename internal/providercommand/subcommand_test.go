package providercommand_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/providercommand"
)

func TestBeforeSubcommandPreservesWrapperAndOptionValues(t *testing.T) {
	for _, test := range []struct {
		name, subcommand string
		args, want       []string
	}{
		{"profile-named-acp", "acp", []string{"--profile", "acp", "acp"}, []string{"--profile", "acp"}},
		{"profile-without-subcommand", "acp", []string{"--profile", "acp"}, []string{"--profile", "acp"}},
		{"wrapper-and-session-options", "acp", []string{"wrapper.js", "--", "--profile", "acp", "acp", "--label", "acp"}, []string{"wrapper.js", "--", "--profile", "acp"}},
		{"inline-profile", "acp", []string{"--profile=acp", "acp"}, []string{"--profile=acp"}},
		{"boolean-option", "acp", []string{"--verbose", "acp"}, []string{"--verbose"}},
		{"another-subcommand", "serve", []string{"--profile", "serve", "serve", "--port", "1234"}, []string{"--profile", "serve"}},
		{"not-a-subcommand", "acp", []string{"--profile", "serve", "--acp"}, []string{"--profile", "serve", "--acp"}},
		{"missing-option-value", "acp", []string{"--profile"}, []string{"--profile"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := slices.Clone(test.args)
			got := providercommand.BeforeSubcommand(test.args, test.subcommand, "--profile")
			if !reflect.DeepEqual(got, test.want) || !reflect.DeepEqual(before, test.args) {
				t.Fatalf("prefix = %q; want %q; input now %q", got, test.want, test.args)
			}
		})
	}
}
