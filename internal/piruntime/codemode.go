package piruntime

// extensionArgs loads BotsTeam's control extension and, when enabled, Pi's
// built-in codemode extension (--no-extensions otherwise skips built-ins).
func extensionArgs(cfg Config) []string {
	if cfg.ExtensionPath == "" {
		return nil
	}
	args := []string{"-e", cfg.ExtensionPath}
	if cfg.Codemode {
		args = append(args, "-e", "builtin:codemode")
	}
	return args
}

// codemodeEnv tells control.ts to activate codemode; never inherited.
func codemodeEnv(cfg Config, env map[string]string) {
	delete(env, "BOTSTEAM_CODEMODE")
	if cfg.Codemode && cfg.ExtensionPath != "" {
		env["BOTSTEAM_CODEMODE"] = "1"
	}
}
