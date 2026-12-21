package web

import (
	"github.com/hellwand/tasmofleet/internal/fleetstatus"
	"github.com/hellwand/tasmofleet/internal/model"
)

// LocationStatus is a location with the rolled-up status of its devices (#1343).
type LocationStatus struct {
	Location model.Location
	Status   fleetstatus.Group
}
