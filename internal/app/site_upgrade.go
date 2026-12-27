package app

import (
	"errors"
	"github.com/Coff0xc/sahara/internal/store"
)

const previousSiteSchema = 22

var errSiteVersion = errors.New("site version mismatch; site-upgrade only migrates a stopped schema 22 setup site to a fresh schema 23 directory")

func supportedSiteSchema(v int) bool {
	return v == store.SchemaVersion || (v == previousSiteSchema && store.SchemaVersion == 23)
}
