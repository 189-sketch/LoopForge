package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"

	"agentflow/internal/domain"
)

func TestGenericHTTPRepositoryNeedsNoHostingAdapter(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	for _, test := range []struct{ provider, address string }{
		{domain.RepositoryProviderHTTPS, "https://unfamiliar.example.org/team/code.git"},
		{domain.RepositoryProviderHTTP, "http://192.0.2.10:8080/team/code.git"},
	} {
		resp := cvBRequest(t, f, http.MethodPost, "/api/repositories", map[string]string{"projectId": "platform", "repoUrl": test.address}, true)
		var r domain.Repository
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &r) != nil || r.Provider != test.provider || r.CloneURL != test.address || r.GongfengProjectID != "" {
			t.Fatalf("generic repository %s: HTTP %d %s", test.address, resp.Code, resp.Body.String())
		}
	}
	for _, address := range []string{"https://user:token@unfamiliar.example.org/team/code", "https://unfamiliar.example.org/team/code?token=x", "https://unfamiliar.example.org/team/../code"} {
		if response := cvBRequest(t, f, http.MethodPost, "/api/repositories", map[string]string{"projectId": "platform", "repoUrl": address}, true); response.Code != http.StatusBadRequest {
			t.Fatalf("unsafe URL accepted: %s", address)
		}
	}
}

func TestGitLabProjectPageRegistersCloneURL(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	resp := cvBRequest(t, f, http.MethodPost, "/api/repositories", map[string]string{
		"projectId": "platform", "repoUrl": "https://gitlab.com/team/backend/app/-/tree/main",
	}, true)
	var r domain.Repository
	if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &r) != nil ||
		r.Provider != domain.RepositoryProviderHTTPS || r.Name != "app" ||
		r.WebURL != "https://gitlab.com/team/backend/app" || r.CloneURL != r.WebURL+".git" {
		t.Fatalf("GitLab repository: HTTP %d %s", resp.Code, resp.Body.String())
	}
}

func TestManagedRepositoryLinkAndExplicitHTTPClone(t *testing.T) {
	t.Setenv("AGENTFLOW_GONGFENG_HOST", "git.managed.example:8080")
	f := cvBNewHTTPFixture(t)
	const remote = "http://git.managed.example:8080/team/code.git"
	for _, test := range []struct{ reference, provider, wantProvider, clone, project string }{
		{remote, "", "gongfeng", "https://git.managed.example:8080/team/code.git", "team/code"},
		{"git clone " + remote, "", domain.RepositoryProviderHTTP, remote, ""},
		{remote, domain.RepositoryProviderHTTP, domain.RepositoryProviderHTTP, remote, ""},
	} {
		resp := cvBRequest(t, f, http.MethodPost, "/api/repositories",
			map[string]string{"projectId": "platform", "repoUrl": test.reference, "provider": test.provider}, true)
		var repository domain.Repository
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &repository) != nil ||
			repository.Provider != test.wantProvider || repository.CloneURL != test.clone || repository.GongfengProjectID != test.project {
			t.Errorf("repository %q with provider %q: HTTP %d %s", test.reference, test.provider, resp.Code, resp.Body.String())
		}
	}
}
