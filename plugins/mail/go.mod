module vernier/plugins/mail

go 1.26.10

require (
	github.com/Azure/go-ntlmssp v0.0.0-20221128193559-754e69321358
	vernier/pkg/pluginapi v0.0.0
)

require golang.org/x/crypto v0.62.0 // indirect

replace vernier/pkg/pluginapi => ../../pkg/pluginapi
