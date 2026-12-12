package backend

import "testing"

func TestBootUUIDMustBeCanonical(t *testing.T) {
	const canonical = "0f8fad5b-d9cb-469f-a165-70867728950e"
	for value, valid := range map[string]bool{
		canonical:                              true,
		"00000000-0000-0000-0000-000000000000": true,
		"":                                     false,
		"0F8fad5b-d9cb-469f-a165-70867728950e": false,
		"0f8fad5b-d9cb-469f-a165-70867728950E": false,
		"0f8fad5bd9cb469fa16570867728950e":     false,
		"0f8fad5b_d9cb_469f_a165_70867728950e": false,
		"0f8fad5b-d9cb-469f-a165-70867728950g": false,
		"urn:uuid:" + canonical:                false,
		"{" + canonical + "}":                  false,
		canonical + "\n":                       false,
		" " + canonical:                        false,
	} {
		identity := queueHandoverDaemon{PID: 2, PGID: 2, Birth: "1", BootUUID: value}
		if err := validateQueueHandoverIdentity(identity); (err == nil) != valid {
			t.Errorf("boot UUID %q: %v", value, err)
		}
		worker := runtimeGenerationAttempt{Token: token(), Attempt: token(), Caller: &queueHandoverDaemon{PID: 2, PGID: 2, Birth: "1", BootUUID: canonical},
			Worker: Object{"pid": 2, "pgid": 2, "boot_uuid": value, "members": []any{Object{"pid": 2, "birth": "1"}}}}
		if err := validateRuntimeGenerationAttempt(worker); (err == nil) != valid {
			t.Errorf("worker boot UUID %q: %v", value, err)
		}
	}
}
