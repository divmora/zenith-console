package store

// KindSetup marks a task that only prepares a repository's environment, to
// try it: no agent, no model.
const KindSetup = "setup"

// SettingSandboxImages is the settings row with the images repositories may
// use besides the console's default, a JSON list.
const SettingSandboxImages = "sandbox_images"

// RepoEnvironment is what a repository's sandboxes need to build and test
// it.
type RepoEnvironment struct {
	// Image is the sandbox image ("" = the console's default).
	Image string `json:"image,omitempty"`
	// SetupScript runs with bash after the clone and before the agent.
	SetupScript string `json:"setup_script,omitempty"`
	// Variables are set for the setup script and the agent's commands.
	Variables []RepoVariable `json:"variables,omitempty"`
}

// RepoVariable is one environment variable: a plain value, or a secret that
// stays in the console's environment.
type RepoVariable struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	// SecretEnv names the console's variable that holds the value.
	SecretEnv string `json:"secret_env,omitempty"`
	// Agent: the agent's commands get the secret too, not only the setup
	// script. Plain variables always reach both.
	Agent bool `json:"agent,omitempty"`
}
