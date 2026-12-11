package tunnel

import (
	"strings"
	"time"
)

type State struct {
	ID                 string         `json:"id"`
	AccountID          string         `json:"accountId,omitempty"`
	Name               string         `json:"name"`
	DisplayName        string         `json:"displayName,omitempty"`
	OriginURL          string         `json:"originUrl"`
	ConfigMode         string         `json:"configMode,omitempty"`
	ConfigSource       string         `json:"configSource,omitempty"`
	Ingress            *Ingress       `json:"ingress,omitempty"`
	OriginRequest      *OriginRequest `json:"originRequest,omitempty"`
	Protocol           string         `json:"protocol"`
	Revision           int64          `json:"revision"`
	Ownership          string         `json:"ownership"`
	ConfigState        string         `json:"localConfigState"`
	RuntimeMode        string         `json:"runtimeMode"`
	RuntimeState       string         `json:"localRuntimeState"`
	AutoStart          bool           `json:"autoStart"`
	RemoteState        string         `json:"remoteState"`
	Connections        int            `json:"connections"`
	CredentialsPresent bool           `json:"credentialsPresent"`
	RestartRequired    bool           `json:"restartRequired"`
	IngressRuleCount   int            `json:"ingressRuleCount,omitempty"`
	IngressHosts       []string       `json:"ingressHosts,omitempty"`
	CreatedAt          time.Time      `json:"createdAt"`
	UpdatedAt          time.Time      `json:"updatedAt"`
	LastError          string         `json:"lastError,omitempty"`
	DNSRoutes          []string       `json:"dnsRoutes,omitempty"`
	DNSBindings        []DNSBinding   `json:"dnsBindings,omitempty"`
}

type DNSBinding struct {
	AccountID         string    `json:"accountId"`
	ZoneID            string    `json:"zoneId"`
	RecordID          string    `json:"recordId"`
	Name              string    `json:"name"`
	Type              string    `json:"type"`
	Target            string    `json:"target"`
	Proxied           bool      `json:"proxied"`
	Source            string    `json:"source"`
	VerificationState string    `json:"verificationState"`
	CheckedAt         time.Time `json:"checkedAt"`
}

type Input struct {
	AccountID           string         `json:"accountId,omitempty"`
	ConfigSource        string         `json:"configSource,omitempty"`
	Name                string         `json:"name"`
	OriginURL           string         `json:"originUrl"`
	ConfigMode          string         `json:"configMode,omitempty"`
	Ingress             *Ingress       `json:"ingress,omitempty"`
	OriginRequest       *OriginRequest `json:"originRequest,omitempty"`
	Protocol            string         `json:"protocol"`
	AutoStart           bool           `json:"autoStart"`
	StartAfterCreate    bool           `json:"startAfterCreate"`
	Domain              string         `json:"domain"`
	OverwriteDNS        bool           `json:"overwriteDNS"`
	ConfirmOverwriteDNS bool           `json:"confirmOverwriteDNS"`
}

type Patch struct {
	Revision          int64          `json:"revision"`
	ConfigMode        string         `json:"configMode,omitempty"`
	Ingress           *Ingress       `json:"ingress,omitempty"`
	OriginRequest     *OriginRequest `json:"originRequest"`
	ConfirmModeChange bool           `json:"confirmModeChange,omitempty"`
	OriginURL         string         `json:"originUrl"`
	Protocol          string         `json:"protocol"`
	DisplayName       string         `json:"displayName"`
}

type View struct {
	State
	RemoteCreatedAt time.Time `json:"remoteCreatedAt"`
}

func CreateTarget(input Input) string {
	if input.AccountID == "" || input.AccountID == "legacy" {
		return "tunnel:create:" + strings.ToLower(input.Name)
	}
	return "tunnel:create:" + input.AccountID + ":" + strings.ToLower(input.Name)
}
