package sandbox

// On Windows the sandbox is Microsoft's MXC (https://github.com/microsoft/mxc). Urumi runs its executor,
// wxc-exec.exe, which ships next to urumi.exe in the Windows download. Urumi only runs the exact files
// below, so a changed or swapped wxc-exec.exe is refused.
const (
	// MXCVersion is the MXC release Urumi uses.
	MXCVersion = "1.2.0"
	// MXCPackageURL is the npm package that carries Microsoft's signed wxc-exec.exe for each processor.
	MXCPackageURL = "https://registry.npmjs.org/@microsoft/mxc-sdk/-/mxc-sdk-" + MXCVersion + ".tgz"
	// MXCPackageSHA256 is the package's SHA-256.
	MXCPackageSHA256 = "558cf66934a8f0c7f20f5dfd22821ce0f1f65dba0de169cba88defb77135e40d"
	// WxcExecName is the executor's file name.
	WxcExecName = "wxc-exec.exe"
)

// WxcExec lists, for each Go processor name, where wxc-exec.exe is in the package and its SHA-256.
var WxcExec = map[string]struct{ PackagePath, SHA256 string }{
	"amd64": {"package/bin/x64/wxc-exec.exe", "9c2b91cee2a44e11b0b34a625effdbdfc241352385f720f2b309309289425f81"},
	"arm64": {"package/bin/arm64/wxc-exec.exe", "e068714a4de7d7e1a865cad18b523641e4bd11d383e9bafdd5196b0a094987ac"},
}
