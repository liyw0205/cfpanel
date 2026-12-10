package apps

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/liyw0205/cfpanel/internal/cloudflareapi"
)

type WorkerRoutingProjection struct {
	AccountID         string                              `json:"accountId"`
	Name              string                              `json:"name"`
	Tag               string                              `json:"tag"`
	Domains           []cloudflareapi.WorkerRoutingDomain `json:"domains"`
	Routes            []cloudflareapi.WorkerRoutingRoute  `json:"routes"`
	Dev               cloudflareapi.WorkerDev             `json:"dev"`
	SourceFingerprint string                              `json:"sourceFingerprint"`
	Digest            string                              `json:"digest"`
}

// Only the complete reader supplies SourceFingerprint; the local digest cannot
// reconstruct its opaque hash, which also covers private unknown fields.
func ProjectWorkerRouting(accountID string, state cloudflareapi.WorkerRoutingState) (WorkerRoutingProjection, error) {
	p := WorkerRoutingProjection{
		AccountID: accountID, Name: state.Name, Tag: state.Tag,
		Domains: state.Domains, Routes: state.Routes, Dev: state.Dev,
		SourceFingerprint: state.Fingerprint,
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return WorkerRoutingProjection{}, cloudflareapi.ErrWorkerRoutingIncomplete
	}
	var copied WorkerRoutingProjection
	if err := json.Unmarshal(raw, &copied); err != nil {
		return WorkerRoutingProjection{}, cloudflareapi.ErrWorkerRoutingIncomplete
	}
	if copied.Domains == nil {
		copied.Domains = []cloudflareapi.WorkerRoutingDomain{}
	}
	if copied.Routes == nil {
		copied.Routes = []cloudflareapi.WorkerRoutingRoute{}
	}
	sort.Slice(copied.Domains, func(i, j int) bool { return copied.Domains[i].ID < copied.Domains[j].ID })
	sort.Slice(copied.Routes, func(i, j int) bool { return copied.Routes[i].ID < copied.Routes[j].ID })
	copied.Digest = workerRoutingProjectionDigest(copied)
	if err := ValidateWorkerRoutingProjection(copied); err != nil {
		return WorkerRoutingProjection{}, cloudflareapi.ErrWorkerRoutingIncomplete
	}
	return copied, nil
}

func workerRoutingProjectionDigest(p WorkerRoutingProjection) string {
	p.Digest = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
