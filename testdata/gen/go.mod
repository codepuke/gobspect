module github.com/codepuke/gobspect/testdata/gen

go 1.26.2

require (
	github.com/codepuke/gobspect v0.0.0
	github.com/google/uuid v1.6.0
	github.com/shopspring/decimal v1.5.0
	github.com/stretchr/testify v1.11.1
)

require (
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/pmezard/go-difflib v1.0.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/codepuke/gobspect => ../..
