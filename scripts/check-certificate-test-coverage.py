"""Require executed API-certificate rotation regressions, not a green empty run."""
import json
import sys

PACKAGE = "github.com/PastureStack/load-balancer-controller/controller/rancher"
REQUIRED = {
    "TestAPICertificateRotationWithoutMetadataChange",
    "TestAPICertificateReadFailureKeepsBaselineAndRetries",
    "TestAPICertificateMissingOrAmbiguousMaterialRejected",
    "TestAPICertificateWatchTracksOnlyCurrentReferences",
    "TestAPICertificateRotationSchedulesExistingApplyQueue",
    "TestAPICertificateWatcherStopsWithoutReadingOrScheduling",
    "TestAPICertificatePollConcurrentReferenceRemoval",
    "TestAPICertificateConcurrentFetchAndPoll",
}


def check(lines):
    events = [json.loads(line) for line in lines if line.strip()]
    passed = {e.get("Test") for e in events if e.get("Package") == PACKAGE and e.get("Action") == "pass"}
    assert not any(e.get("Action") in ("fail", "skip") and
                   (e.get("Action") == "fail" or e.get("Test") in REQUIRED) for e in events), "failed/skipped regression"
    assert REQUIRED <= passed, "missing executed certificate regressions: " + str(sorted(REQUIRED - passed))
    assert any(e.get("Package") == PACKAGE and e.get("Action") == "pass" and not e.get("Test") for e in events), "package did not complete"
    return len(REQUIRED)


if __name__ == "__main__":
    with open(sys.argv[1], encoding="utf-8") as stream:
        print("Executed certificate rotation regressions:", check(stream))
