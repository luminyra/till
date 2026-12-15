module github.com/luminyra/till/sdk

go 1.27

replace github.com/luminyra/till/api => ../api

require (
	github.com/luminyra/dove v0.5.0
	github.com/luminyra/hail v0.7.0
	github.com/luminyra/till/api v0.0.0-00010101000000-000000000000
	google.golang.org/grpc v1.86.0
)

require (
	github.com/luminyra/codec v0.4.0 // indirect
	github.com/luminyra/coll v0.1.2 // indirect
	github.com/luminyra/conc v0.4.0 // indirect
	github.com/luminyra/disc v0.3.1 // indirect
	github.com/luminyra/errs v0.2.0 // indirect
	github.com/luminyra/fp v0.3.0 // indirect
	github.com/luminyra/resil v0.6.1 // indirect
	github.com/luminyra/rx v0.3.0 // indirect
	github.com/luminyra/trans v0.6.0 // indirect
	github.com/luminyra/trans/proto v0.3.3 // indirect
	github.com/luminyra/trans/rest v0.4.0 // indirect
	github.com/luminyra/trans/rpc v0.5.1 // indirect
	github.com/luminyra/veto v0.3.1 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20261214173527-5f09e1c32006 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)
