module github.com/codepuke/gobspect/testdata/gen

go 1.26.2

require (
	github.com/codepuke/gobspect v0.0.0
	github.com/google/uuid v1.6.0
	github.com/shopspring/decimal v1.6.0
	github.com/stretchr/testify v1.12.1
)

require go.yaml.in/yaml/v3 v3.0.6 // indirect

replace github.com/codepuke/gobspect => ../..
