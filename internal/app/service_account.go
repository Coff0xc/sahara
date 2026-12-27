package app

import (
	"errors"
	"github.com/Coff0xc/sahara/internal/config"
)

func controlConfig(site, state string) (config.Config, error) {
	if site == "" {
		return config.Load(state)
	}
	if state != "" {
		return config.Config{}, errors.New("choose --site or --state-dir")
	}
	profile, err := readLocalSite(site)
	if err != nil {
		return config.Config{}, err
	}
	return profile.roleConfig(site, "control")
}
