package cloudflareapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
)

var ErrWorkerRoutingChanged = errors.New("Worker 域名或路由在读取期间已变化，请重新读取；未提交修改")
var ErrWorkerRoutingIncomplete = errors.New("无法核对 Worker 的完整域名与路由范围；未提交修改")

type WorkerRoutingDomain struct {
	WorkerDomain
	Editable bool `json:"editable"`
}

type WorkerRoutingRoute struct {
	WorkerRoute
	ZoneID   string `json:"zoneId"`
	ZoneName string `json:"zoneName"`
}

type WorkerRoutingState struct {
	Name        string                `json:"name"`
	Tag         string                `json:"tag"`
	Domains     []WorkerRoutingDomain `json:"domains"`
	Routes      []WorkerRoutingRoute  `json:"routes"`
	Dev         WorkerDev             `json:"dev"`
	Fingerprint string                `json:"fingerprint"`
}

// A zone list cannot prove all routes are visible. Start from the service's
// complete route index, then verify each association against its owning zone.
func (c *Client) ReadWorkerRoutingState(ctx context.Context, token, accountID, name string) (WorkerRoutingState, error) {
	if token == "" || !ValidAccountID(accountID) || !ValidWorkerName(name) {
		return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
	}
	first, err := c.readWorkerRoutingState(ctx, token, accountID, name)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	current, err := c.readWorkerRoutingState(ctx, token, accountID, name)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	if first.Fingerprint != current.Fingerprint {
		return WorkerRoutingState{}, ErrWorkerRoutingChanged
	}
	return current, nil
}

func (c *Client) readWorkerRoutingState(ctx context.Context, token, accountID, name string) (WorkerRoutingState, error) {
	worker, err := c.ReadWorker(ctx, token, accountID, name)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	if !ValidAccountID(worker.Tag) || worker.ETag == "" {
		return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
	}
	servicePath := "/accounts/" + accountID + "/workers/services/" + name
	var service struct {
		ID      string `json:"id"`
		Default struct {
			Environment string                         `json:"environment"`
			Script      struct{ ID, Tag, ETag string } `json:"script"`
		} `json:"default_environment"`
		Environments []struct{ Environment string } `json:"environments"`
	}
	if _, err := c.JSON(ctx, token, http.MethodGet, servicePath, nil, &service); err != nil {
		return WorkerRoutingState{}, err
	}
	if service.ID != name || service.Default.Environment != "production" || service.Default.Script.ID != name || service.Default.Script.Tag != worker.Tag || service.Default.Script.ETag != worker.ETag || len(service.Environments) != 1 || service.Environments[0].Environment != "production" {
		return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
	}
	var rawRoutes []json.RawMessage
	info, err := c.JSON(ctx, token, http.MethodGet, servicePath+"/environments/production/routes?show_zonename=true", nil, &rawRoutes)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	if rawRoutes == nil || !completeDeleteList(info, len(rawRoutes)) || info.Page != 0 && info.Page != 1 {
		return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
	}
	domains, err := c.WorkerDomains(ctx, token, accountID)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	state := WorkerRoutingState{Name: name, Tag: worker.Tag, Domains: []WorkerRoutingDomain{}, Routes: []WorkerRoutingRoute{}}
	domainHashes, routeHashes := []string{}, []string{}
	sort.Slice(domains, func(i, j int) bool { return domains[i].ID < domains[j].ID })
	for _, domain := range domains {
		if domain.Service == name {
			state.Domains = append(state.Domains, WorkerRoutingDomain{WorkerDomain: domain, Editable: domain.routingEditable})
			domainHashes = append(domainHashes, domain.routingFingerprint)
		}
	}
	seen, zones, zoneRoutes := map[string]bool{}, map[string]WorkerZone{}, map[string][]WorkerRoute{}
	indexed := map[string]string{}
	var accountZones []WorkerZone
	loadedZones := false
	for _, raw := range rawRoutes {
		var route struct {
			ID, Pattern, Script string
			ZoneID              string `json:"zone_id"`
			ZoneName            string `json:"zone_name"`
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &route) != nil || json.Unmarshal(raw, &fields) != nil || fields == nil || !ValidAccountID(route.ID) || seen[route.ID] || route.Pattern == "" || route.Script != name {
			return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
		}
		seen[route.ID] = true
		if route.ZoneID == "" {
			if !loadedZones {
				accountZones, err = c.WorkerZones(ctx, token, accountID)
				if err != nil {
					return WorkerRoutingState{}, err
				}
				loadedZones = true
			}
			matches := 0
			for _, zone := range accountZones {
				if zone.Name == route.ZoneName {
					route.ZoneID, matches = zone.ID, matches+1
				}
			}
			if matches != 1 {
				return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
			}
		}
		zone, ok := zones[route.ZoneID]
		if !ok {
			zone, err = c.WorkerRouteZone(ctx, token, accountID, route.ZoneID)
			if err != nil {
				return WorkerRoutingState{}, err
			}
			zones[route.ZoneID] = zone
			zoneRoutes[route.ZoneID], err = c.WorkerRoutes(ctx, token, route.ZoneID)
			if err != nil {
				return WorkerRoutingState{}, err
			}
		}
		if route.ZoneName != "" && route.ZoneName != zone.Name {
			return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
		}
		matched := false
		for _, item := range zoneRoutes[route.ZoneID] {
			if item.ID == route.ID && item.Pattern == route.Pattern && item.Script == name {
				if normalized, _, err := NormalizeWorkerRoute(item.Pattern); err != nil || normalized != item.Pattern {
					item.Editable = false
				}
				for key := range fields {
					if key != "id" && key != "pattern" && key != "script" && key != "zone_id" && key != "zone_name" {
						item.Editable = false
					}
				}
				state.Routes = append(state.Routes, WorkerRoutingRoute{WorkerRoute: item, ZoneID: zone.ID, ZoneName: zone.Name})
				indexed[item.ID] = zone.ID
				routeHashes = append(routeHashes, workerDigest([]any{zone.ID, zone.Name, item.Fingerprint, fields}))
				matched = true
				break
			}
		}
		if !matched {
			return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
		}
	}
	for zoneID, items := range zoneRoutes {
		for _, item := range items {
			if item.Script == name && indexed[item.ID] != zoneID {
				return WorkerRoutingState{}, ErrWorkerRoutingIncomplete
			}
		}
	}
	state.Dev, err = c.ReadWorkerDev(ctx, token, accountID, name)
	if err != nil {
		return WorkerRoutingState{}, err
	}
	sort.Strings(routeHashes)
	sort.Slice(state.Routes, func(i, j int) bool { return state.Routes[i].ID < state.Routes[j].ID })
	state.Fingerprint = workerDigest([]any{accountID, name, worker.Tag, domainHashes, routeHashes, state.Dev.Fingerprint, state.Dev.Hostname})
	return state, nil
}
