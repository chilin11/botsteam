package remotessh

import _ "embed"

//go:embed control.ts
var remoteControl []byte

func RemoteControlExtension() []byte       { return append([]byte(nil), remoteControl...) }
func RemoteControlExtensionSHA256() string { return digest(remoteControl) }
