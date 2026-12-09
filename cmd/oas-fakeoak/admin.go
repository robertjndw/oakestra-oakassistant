package main

import (
	"net/http"

	"github.com/robertjndw/oakestra-oakassistant/internal/httpx"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
)

// admin is the /__fake API that tests and demos use to simulate nodes
// joining, changing and leaving, and containers exiting. It is not part of
// Oakestra.
type admin struct {
	fake     *oakestratest.Fake
	defaults flags
}

func (a *admin) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /__fake/nodes", a.listNodes)
	mux.HandleFunc("POST /__fake/nodes", a.addNode)
	mux.HandleFunc("PATCH /__fake/nodes/{name}", a.updateNode)
	mux.HandleFunc("DELETE /__fake/nodes/{name}", a.removeNode)
	mux.HandleFunc("GET /__fake/services", a.listServices)
	mux.HandleFunc("POST /__fake/services/{id}/exit", a.exitService)
}

// addNodeRequest is the body of POST /__fake/nodes. Every field is
// optional; omitted ones take the command-line defaults.
type addNodeRequest struct {
	Name     string `json:"name"`
	Cluster  string `json:"cluster"`
	IP       string `json:"ip"`
	Arch     string `json:"arch"`
	MemoryMB int    `json:"memory_mb"`
	UsedMB   int    `json:"used_mb"`
	VCPUs    int    `json:"vcpus"`
	// CSIDrivers replaces the default driver list; [] means none.
	CSIDrivers []string `json:"csi_drivers"`
}

func (a *admin) listNodes(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"nodes": a.fake.Nodes()})
}

func (a *admin) addNode(w http.ResponseWriter, r *http.Request) {
	var req addNodeRequest
	if r.ContentLength != 0 {
		if err := httpx.ReadJSON(r, &req); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	spec := nodeSpec(a.defaults, req.Name)
	if req.IP != "" {
		spec.IP = req.IP
	}
	if req.Arch != "" {
		spec.Arch = req.Arch
	}
	if req.MemoryMB > 0 {
		spec.MemoryMB = req.MemoryMB
	}
	if req.UsedMB > 0 {
		spec.UsedMB = req.UsedMB
	}
	if req.VCPUs > 0 {
		spec.VCPUs = req.VCPUs
	}
	spec.CSIDrivers = req.CSIDrivers
	cluster := req.Cluster
	if cluster == "" {
		cluster = clusterName(0)
	}
	n, err := a.fake.AddNode(cluster, spec)
	if err != nil {
		httpx.WriteError(w, r, httpx.Conflict("%v", err))
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, n)
}

// updateNodeRequest is the body of PATCH /__fake/nodes/{name}.
type updateNodeRequest struct {
	UsedMB     *int      `json:"used_mb"`
	MemoryMB   *int      `json:"memory_mb"`
	Active     *bool     `json:"active"`
	CSIDrivers *[]string `json:"csi_drivers"`
}

func (a *admin) updateNode(w http.ResponseWriter, r *http.Request) {
	var req updateNodeRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	n, err := a.fake.UpdateNode(r.PathValue("name"), oakestratest.NodeUpdate{
		UsedMB: req.UsedMB, MemoryMB: req.MemoryMB, Active: req.Active, CSIDrivers: req.CSIDrivers,
	})
	if err != nil {
		httpx.WriteError(w, r, httpx.NotFound("%v", err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, n)
}

func (a *admin) removeNode(w http.ResponseWriter, r *http.Request) {
	if err := a.fake.RemoveNode(r.PathValue("name")); err != nil {
		httpx.WriteError(w, r, httpx.NotFound("%v", err))
		return
	}
	httpx.NoContent(w)
}

func (a *admin) listServices(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"services": a.fake.Services()})
}

// exitRequest is the body of POST /__fake/services/{id}/exit. An empty body
// means exit code 0.
type exitRequest struct {
	Code int `json:"code"`
}

func (a *admin) exitService(w http.ResponseWriter, r *http.Request) {
	var req exitRequest
	if r.ContentLength != 0 {
		if err := httpx.ReadJSON(r, &req); err != nil {
			httpx.WriteError(w, r, err)
			return
		}
	}
	id := r.PathValue("id")
	if err := a.fake.ExitInstance(id, req.Code); err != nil {
		httpx.WriteError(w, r, httpx.NotFound("%v", err))
		return
	}
	svc, _ := a.fake.Service(id)
	httpx.WriteJSON(w, http.StatusOK, svc)
}
