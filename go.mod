module github.com/awbuana/featuretag

go 1.24.0

require (
	golang.org/x/tools v0.42.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	golang.org/x/mod v0.33.0 // indirect
	golang.org/x/sync v0.19.0 // indirect
)

retract v0.1.0 // Does not build with Go 1.23+ (old golang.org/x/tools); use v0.1.1.
