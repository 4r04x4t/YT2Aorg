package wire

import (
	"strings"
	"testing"
)

// Behaviour is covered by the Windows installer job; this keeps the mistakes
// that broke it from coming back unnoticed on other systems.
func TestPowerShellInstallerAvoidsKnownMistakes(t *testing.T) {
	t.Parallel()

	script := deployFile(t, "install.ps1")
	for _, wrong := range []string{
		"-LiteralPath (Join-Path $source '*')", // -LiteralPath does not expand wildcards
		"$env:YT2AORG_HOME = $serviceHome",     // setup would run tools the service can replace
	} {
		if strings.Contains(script, wrong) {
			t.Errorf("install.ps1 contains %q", wrong)
		}
	}
	for _, required := range []string{
		"$PSBoundParameters.ContainsKey('BinDir')",
		"$env:YT2AORG_HOME = $toolsHome",
		`"Path=$(Join-Path $toolsHome 'bin');$env:Path"`,
		"@($current.Split(';')", // or a user PATH with one entry is destroyed
		"\n  Protect-ServiceTools $serviceHome\n",
	} {
		if !strings.Contains(script, required) {
			t.Errorf("install.ps1 lacks %q", required)
		}
	}
}

// A service does not start in the directory of the installer's prompt.
func TestPowerShellInstallerWritesAbsolutePaths(t *testing.T) {
	t.Parallel()

	const absolute = "$ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath("
	assertInOrder(t, deployFile(t, "install.ps1"), "\n$BinDir = "+absolute+"$BinDir)", "\nfunction ",
		"$serviceHome = "+absolute+"$serviceHome)", "return $serviceHome")
}

// "Started" is claimed only after setup has finished and the server, which
// checks its own configuration, has kept running.
func TestPowerShellInstallerReportsTheRealServiceState(t *testing.T) {
	t.Parallel()

	assertInOrder(t, deployFile(t, "install.ps1"), "$SetupState = 'was skipped'", "\nfunction Invoke-Setup",
		"$script:SetupState = 'finished'", "$script:SetupState = 'did not finish'",
		"\nfunction Install-WindowsService", "Start-Service -Name $ServiceName",
		"if ($SetupState -ne 'finished') {", "return", "if (-not (Test-ServiceKeepsRunning)) {", "Fail ",
		"installed and started Windows service")
}

// Without the service's keys file, check reports the administrator's own keys.
func TestDocumentedServiceCommandsUseTheKeysOfTheService(t *testing.T) {
	t.Parallel()

	_, section, _ := strings.Cut(repositoryFile(t, "docs/deploy/install-script.md"), "\n### Commands for the service\n")
	section, _, _ = strings.Cut(section, "\n## ")
	parts := strings.Split(section, "```")
	if len(parts) != 9 {
		t.Fatalf("want one command block each for Linux, FreeBSD, macOS and Windows:\n%s", section)
	}
	for i := 1; i < len(parts); i += 2 {
		if !strings.Contains(parts[i], "IA_CONFIG_FILE") || !strings.Contains(parts[i], "yt2aorg check") {
			t.Errorf("this does not check the service:\n%s", parts[i])
		}
	}
}
