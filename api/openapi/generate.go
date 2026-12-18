package openapi

//go:generate go tool oapi-codegen --config=config.yaml openapi.yaml
//go:generate go run ./patchgen
//go:generate go run ./sdkgen
