package initializer

import (
	"testing"
	"time"

	"code.cloudfoundry.org/clock/fakeclock"
	fakeexecutor "code.cloudfoundry.org/executor/fakes"
	"code.cloudfoundry.org/executor/gardenhealth"
	"code.cloudfoundry.org/executor/kuberneteshealth"
	"code.cloudfoundry.org/lager/v3/lagertest"
	"github.com/tedsuo/ifrit"
)

func TestHealthCheckMemberSelection(t *testing.T) {
	for _, useKubernetes := range []bool{false, true} {
		name := "garden_health_checker"
		var checker *kuberneteshealth.Checker
		if useKubernetes {
			name = "kubernetes_health_checker"
			checker = kuberneteshealth.NewChecker(nil)
		}
		t.Run(name, func(t *testing.T) {
			member := newHealthCheckMember(
				lagertest.NewTestLogger("test"),
				ExecutorConfig{UseKubernetesGardenClient: useKubernetes},
				"", nil, checker, &fakeexecutor.FakeClient{}, nil, fakeclock.NewFakeClock(time.Now()),
			)
			if member.Name != name {
				t.Fatalf("health checker = %q, want %q", member.Name, name)
			}
			if useKubernetes {
				if _, ok := member.Runner.(ifrit.RunFunc); !ok {
					t.Fatalf("Kubernetes health runner has type %T", member.Runner)
				}
			} else if _, ok := member.Runner.(*gardenhealth.Runner); !ok {
				t.Fatalf("Garden health runner has type %T", member.Runner)
			}
		})
	}
}
