package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestRoutesPage(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	if err := f.routes.Store.SaveRouteRest(t.Context(), domain.RouteRest{
		Route: "home", Site: "youtube.com", Until: time.Now().Add(time.Hour), Strikes: 1, Since: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	admin := f.login(adminID)
	var routes siteRoutesView
	admin.get(siteRoutesPath, &routes)
	if len(routes.Routes) != 1 || routes.Routes[0].Name != "home" || routes.Routes[0].Kind != "proxy" || len(routes.Routes[0].Rests) != 1 {
		t.Fatalf("routes = %+v", routes)
	}
	var test siteRouteTestView
	admin.call("POST", siteRoutesPath+"/home/test", nil, http.StatusOK, &test)
	if !test.OK || test.Problem != nil {
		t.Errorf("test = %+v", test)
	}
	admin.call("POST", siteRoutesPath+"/home/off", nil, http.StatusOK, &routes)
	wantEqual(t, "state after switching off", routes.Routes[0].State, "off")
	admin.call("POST", siteRoutesPath+"/home/on", nil, http.StatusOK, &routes)
	wantEqual(t, "state after switching on", routes.Routes[0].State, "up")
	admin.refused("POST", siteRoutesPath+"/other/off", nil, http.StatusNotFound, "not_found")
}
