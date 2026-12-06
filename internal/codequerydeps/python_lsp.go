package codequerydeps

import "path/filepath"

// Official standalone ty executables inside the publisher's PyPI wheels. Serena's
// python_ty backend launches `ty server` directly, without Node or a second uv install.
var tyWheels = map[string]struct{ path, sha string }{
	"aarch64-apple-darwin":      {"d7/6a/48afc255fe5b6d30c566c4567b9ba71abe72fbf900228d434b18f3aa2295/ty-0.0.115-py3-none-macosx_11_0_arm64.whl", "1d8360da852e5944d6d93b06c87ae2415b3287857cab710d1345e2ec05bce4dd"},
	"aarch64-unknown-linux-gnu": {"b1/16/6b0314c216b68a56d0b288fb32c2fee44f1a9b3d7b2174d660152155df7b/ty-0.0.115-py3-none-manylinux_2_17_aarch64.manylinux2014_aarch64.whl", "58b320cc69162c409988cf406f3864bb0e10c6e9daaa33fa7cd7881cd50f26ae"},
	"x86_64-unknown-linux-gnu":  {"ad/28/a1b66ec9f022bc67d92caacf6aa395227d734aac45d41a7b159f8d565974/ty-0.0.115-py3-none-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", "4aaa22f508e9c44bd71bd9698b20c472448ee321df01d8d302c47697d868cee6"},
	"x86_64-pc-windows-msvc":    {"46/02/fea3875078c793e772a4d7f117b9d5c6b14120906e131f6f81ee11b1c73a/ty-0.0.115-py3-none-win_amd64.whl", "e5cc581fb0a3a269fc933b941b8375a780e65376bf9f42032fb604a6d5be9063"},
}

func (i *installer) pythonLSP() (string, error) {
	asset := tyWheels[i.p.triple]
	name := exe("ty")
	return i.component("ty-0.0.115", "ty", name, func(d string) error {
		a, e := i.fetch("https://files.pythonhosted.org/packages/"+asset.path, asset.sha)
		if e != nil {
			return e
		}
		return unpack(i.ctx, a, ".zip", d, "ty-0.0.115.data/scripts/"+name, filepath.Base(name))
	})
}
