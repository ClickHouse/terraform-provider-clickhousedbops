package tests

import _ "embed"

//go:embed config-single.xml
var ConfigSingle string

//go:embed config-single-read-write-grants.xml
var ConfigSingleReadWriteGrants string

//go:embed config-replicated.xml
var ConfigReplicated string

//go:embed config-localfile.xml
var ConfigLocalfile string

//go:embed keeper_config.d/listen.xml
var KeeperListen string
