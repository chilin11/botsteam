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

// codemodeEnv tells control.ts to activate codemode and keeps host-owned fast
// mode flags from leaking out of the parent shell environment.
func codemodeEnv(cfg Config, env map[string]string) {
	delete(env, "BOTSTEAM_CODEMODE")
	if cfg.Codemode && cfg.ExtensionPath != "" {
		env["BOTSTEAM_CODEMODE"] = "1"
	}
	for _, k := range []string{"BOTSTEAM_FAST_MODE", "BOTSTEAM_FAST_MODE_PROVIDER", "BOTSTEAM_FAST_MODE_MODEL"} {
		if v, ok := cfg.Env[k]; ok && v != "" {
			env[k] = v
		} else {
			delete(env, k)
		}
	}
}
