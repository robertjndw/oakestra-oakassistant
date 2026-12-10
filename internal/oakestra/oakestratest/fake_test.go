package oakestratest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra"
	"github.com/robertjndw/oakestra-oakassistant/internal/oakestra/oakestratest"
)

func driverNames(n oakestra.NodeResource) []string {
	var out []string
	for _, d := range n.CSIDrivers {
		out = append(out, d.Name)
	}
	return out
}

// The abstractor reports each node's own driver list in the node engine's
// object format, and the cluster list aggregates them as names.
func TestCSIDriversReported(t *testing.T) {
	fake := oakestratest.New(oakestratest.Options{})
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.AddCluster("edge", "10.0.0.2")
	for _, spec := range []oakestratest.NodeSpec{
		{Name: "default"},
		{Name: "both", CSIDrivers: []string{oakestra.HostpathCSIDriver, nfsDriver}},
		{Name: "none", CSIDrivers: []string{}},
	} {
		if _, err := fake.AddNode("edge", spec); err != nil {
			t.Fatal(err)
		}
	}

	resp, err := http.Get(srv.URL + oakestratest.AbstractorPath("edge") + "/api/v1/resources/")
	if err != nil {
		t.Fatal(err)
	}
	var raw []struct {
		Name string `json:"candidate_name"`
		CSI  []struct {
			Name     string `json:"csi_driver_name"`
			Endpoint string `json:"csi_driver_endpoint"`
		} `json:"csi_drivers"`
	}
	err = json.NewDecoder(resp.Body).Decode(&raw)
	_ = resp.Body.Close()
	if err != nil || len(raw) != 3 {
		t.Fatalf("resources = %+v, %v", raw, err)
	}
	if len(raw[0].CSI) != 1 || raw[0].CSI[0].Name != oakestra.HostpathCSIDriver || raw[0].CSI[0].Endpoint == "" {
		t.Errorf("default node drivers = %+v", raw[0].CSI)
	}
	if len(raw[1].CSI) != 2 || raw[1].CSI[1].Name != nfsDriver {
		t.Errorf("two-driver node drivers = %+v", raw[1].CSI)
	}
	if len(raw[2].CSI) != 0 {
		t.Errorf("driverless node drivers = %+v", raw[2].CSI)
	}

	c, err := oakestra.New(oakestratest.ClientOptions(srv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	clusters, err := c.ListClusters(t.Context())
	if err != nil || len(clusters) != 1 {
		t.Fatalf("clusters = %+v, %v", clusters, err)
	}
	var agg []string
	for _, d := range clusters[0].CSIDrivers {
		agg = append(agg, d.Name)
	}
	// Sorted by name, as the fake aggregates them.
	if !slices.Equal(agg, []string{nfsDriver, oakestra.HostpathCSIDriver}) {
		t.Errorf("cluster drivers = %v", agg)
	}

	none := []string{}
	n, err := fake.UpdateNode("both", oakestratest.NodeUpdate{CSIDrivers: &none})
	if err != nil || len(n.CSIDrivers) != 0 {
		t.Fatalf("after removing drivers: %v, %v", driverNames(n), err)
	}
}

// nfsDriver stands for any CSI driver a node may lack.
const nfsDriver = "csi.example.org/nfs"

func deployJob(t *testing.T, node string) (oakestratest.ServiceView, *oakestratest.Fake, []oakestratest.Deployment) {
	t.Helper()
	svc, fake, deployed := deployStaged(t, node, 0)
	return svc, fake, deployed()
}

// deployStaged is deployJob with a StageDelay; deployed reports what
// OnDeploy has seen so far.
func deployStaged(t *testing.T, node string, delay time.Duration) (oakestratest.ServiceView, *oakestratest.Fake, func() []oakestratest.Deployment) {
	t.Helper()
	var mu sync.Mutex
	var deployed []oakestratest.Deployment
	fake := oakestratest.New(oakestratest.Options{
		StageDelay: delay,
		OnDeploy: func(_ context.Context, d oakestratest.Deployment) error {
			mu.Lock()
			defer mu.Unlock()
			deployed = append(deployed, d)
			return nil
		},
	})
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.AddCluster("edge", "10.0.0.2")
	if _, err := fake.AddNode("edge", oakestratest.NodeSpec{Name: "nfs1", CSIDrivers: []string{oakestra.HostpathCSIDriver, nfsDriver}}); err != nil {
		t.Fatal(err)
	}
	if _, err := fake.AddNode("edge", oakestratest.NodeSpec{Name: "plain1"}); err != nil {
		t.Fatal(err)
	}
	c, err := oakestra.New(oakestratest.ClientOptions(srv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	app, _ := oakestra.NewApplication(oakestra.ApplicationName, oakestra.ApplicationNamespace, "")
	info, err := oakestra.EnsureApplication(ctx, c, app)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := oakestra.BuildJobService(oakestra.JobSpec{
		Name: oakestra.HashedName("job", node, 6), Namespace: oakestra.ApplicationNamespace, Image: "org/runner:v1",
		Command: []string{"oas-runner"}, MemoryMB: 1024, Cluster: "edge", Node: node,
	})
	if err != nil {
		t.Fatal(err)
	}
	ms.Volumes = []oakestra.Volume{{VolumeID: "v1", CSIDriver: nfsDriver, MountPath: "/cache"}}
	sid, err := c.CreateService(ctx, info.ApplicationID, ms)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeployInstance(ctx, sid); err != nil {
		t.Fatal(err)
	}
	svc, ok := fake.Service(sid)
	if !ok {
		t.Fatal("service vanished")
	}
	return svc, fake, func() []oakestratest.Deployment {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(deployed)
	}
}

func TestStageDelayWalksInstance(t *testing.T) {
	svc, fake, deployed := deployStaged(t, "nfs1", 50*time.Millisecond)
	if st := svc.InstanceList[0].Status; st != oakestra.StatusNodeScheduled || len(deployed()) != 0 {
		t.Fatalf("right after deploy: status %s, deployed %d", st, len(deployed()))
	}
	var seen []string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s, _ := fake.Service(svc.ID)
		st := s.InstanceList[0].Status
		if len(seen) == 0 || seen[len(seen)-1] != st {
			seen = append(seen, st)
		}
		if st == oakestra.StatusRunning {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	want := []string{oakestra.StatusNodeScheduled, oakestra.StatusInstantiation, oakestra.StatusRunning}
	if !slices.Equal(seen, want) {
		t.Fatalf("statuses = %v, want %v", seen, want)
	}
	if len(deployed()) != 1 {
		t.Fatalf("OnDeploy ran %d times", len(deployed()))
	}
}

func TestSetInstanceStatus(t *testing.T) {
	svc, fake, _ := deployJob(t, "nfs1")
	if err := fake.SetInstanceStatus(svc.ID, oakestra.StatusInstantiation, "pulling"); err != nil {
		t.Fatal(err)
	}
	s, _ := fake.Service(svc.ID)
	if st, detail := s.CurrentStatus(); st != oakestra.StatusInstantiation || detail != "pulling" {
		t.Fatalf("status = %s %q", st, detail)
	}
	if err := fake.SetInstanceStatus("missing", oakestra.StatusRunning, ""); err == nil {
		t.Fatal("missing service accepted")
	}
}

func TestSchedulerRejectsMissingCSIDriver(t *testing.T) {
	svc, _, deployed := deployJob(t, "plain1")
	if len(svc.InstanceList) != 0 || len(deployed) != 0 {
		t.Fatalf("instances %+v, deployed %+v", svc.InstanceList, deployed)
	}
	if svc.Status != oakestra.StatusNoActiveClusterWithCap {
		t.Errorf("status = %q", svc.Status)
	}
	want := "node plain1 does not have required CSI driver csi.example.org/nfs (available: [csi.oakestra.io/hostpath])"
	if svc.StatusDetail != want {
		t.Errorf("status_detail = %q, want %q", svc.StatusDetail, want)
	}
}

func TestSchedulerPlacesWhenDriverPresent(t *testing.T) {
	svc, _, deployed := deployJob(t, "nfs1")
	if len(svc.InstanceList) != 1 || svc.InstanceList[0].Status != oakestra.StatusRunning {
		t.Fatalf("instances %+v", svc.InstanceList)
	}
	if len(deployed) != 1 || deployed[0].Node.CandidateName != "nfs1" || len(deployed[0].Volumes) != 1 {
		t.Fatalf("deployed %+v", deployed)
	}
	if !svc.OneShot || !svc.SLA.OneShot {
		t.Fatalf("one_shot lost: service %v, SLA %v", svc.OneShot, svc.SLA.OneShot)
	}
}

func TestNodeIPMayBeAHostname(t *testing.T) {
	svc, fake, _ := deployJob(t, "nfs1")
	if svc.InstanceList[0].PublicIP != "127.0.0.1" {
		t.Fatalf("default public ip = %q", svc.InstanceList[0].PublicIP)
	}
	n, err := fake.AddNode("edge", oakestratest.NodeSpec{Name: "dockerized", IP: "oas-fakeoak"})
	if err != nil || n.IP != "oas-fakeoak" {
		t.Fatalf("node = %+v, %v", n, err)
	}
}

func TestRemoveNodeFailsItsInstances(t *testing.T) {
	var mu sync.Mutex
	var undeployed []oakestratest.Deployment
	fake := oakestratest.New(oakestratest.Options{
		OnUndeploy: func(d oakestratest.Deployment) {
			mu.Lock()
			defer mu.Unlock()
			undeployed = append(undeployed, d)
		},
	})
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.AddCluster("edge", "10.0.0.2")
	if _, err := fake.AddNode("edge", oakestratest.NodeSpec{Name: "worker1"}); err != nil {
		t.Fatal(err)
	}
	c, err := oakestra.New(oakestratest.ClientOptions(srv.URL, "oas", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	app, _ := oakestra.NewApplication("oakassistant", "oas", "")
	info, err := c.CreateApplication(ctx, app)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := oakestra.BuildJobService(oakestra.JobSpec{
		Name: "e1", Namespace: "oas", Image: "img", MemoryMB: 1, Cluster: "edge", Node: "worker1",
	})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := c.CreateService(ctx, info.ApplicationID, ms)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeployInstance(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if err := fake.RemoveNode("worker1"); err != nil {
		t.Fatal(err)
	}
	svc, _ := fake.Service(sid)
	if len(svc.InstanceList) != 1 || svc.InstanceList[0].Status != oakestra.StatusFailed {
		t.Fatalf("instances = %+v", svc.InstanceList)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(undeployed) != 1 || undeployed[0].ServiceID != sid {
		t.Fatalf("undeployed = %+v", undeployed)
	}
}

func TestInactiveNodeLooksStale(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	fake := oakestratest.New(oakestratest.Options{Now: func() time.Time { return now }})
	fake.AddCluster("edge", "10.0.0.2")
	if _, err := fake.AddNode("edge", oakestratest.NodeSpec{Name: "worker1"}); err != nil {
		t.Fatal(err)
	}
	off := false
	n, err := fake.UpdateNode("worker1", oakestratest.NodeUpdate{Active: &off})
	if err != nil {
		t.Fatal(err)
	}
	if n.Active || !n.LastModified.Before(now.Add(-30*time.Second)) {
		t.Fatalf("inactive node = active %v, last modified %v", n.Active, n.LastModified)
	}
}
