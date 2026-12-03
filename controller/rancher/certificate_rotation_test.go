package rancher

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/PastureStack/load-balancer-controller/config"
	"github.com/PastureStack/load-balancer-controller/internal/rancherclient/v2"
)

type rotationCertificates struct {
	client.CertificateOperations
	list func(*client.ListOpts) (*client.CertificateCollection, error)
}

func (c rotationCertificates) List(opts *client.ListOpts) (*client.CertificateCollection, error) {
	return c.list(opts)
}

func rotationFetcher(t *testing.T) (*RCertificateFetcher, *client.Certificate, *int) {
	t.Helper()
	value := &client.Certificate{Name: "used", Key: "key-a", Cert: "cert-a", CertChain: "chain-a"}
	calls := new(int)
	fetcher := &RCertificateFetcher{Client: &client.RancherClient{}}
	fetcher.Client.Certificate = rotationCertificates{list: func(opts *client.ListOpts) (*client.CertificateCollection, error) {
		*calls++
		if opts.Filters["name"] != "used" || opts.Filters["removed_null"] != "1" {
			t.Fatal("query escaped the referenced active certificate")
		}
		return &client.CertificateCollection{Data: []client.Certificate{*value}}, nil
	}}
	if _, err := fetcher.FetchCertificates(&LBMetadata{DefaultCert: "used"}, true); err != nil {
		t.Fatal(err)
	}
	return fetcher, value, calls
}

func TestAPICertificateRotationWithoutMetadataChange(t *testing.T) {
	for _, field := range []string{"certificate", "key", "chain"} {
		t.Run(field, func(t *testing.T) {
			fetcher, value, _ := rotationFetcher(t)
			if fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate) {
				t.Fatal("unchanged certificate scheduled an update")
			}
			switch field {
			case "certificate":
				value.Cert = "cert-b"
			case "key":
				value.Key = "key-b"
			case "chain":
				value.CertChain = "chain-b"
			}
			for i := 0; i < 2; i++ {
				if !fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate) {
					t.Fatal("rotation lost before normal configuration fetch")
				}
			}
			if _, err := fetcher.FetchCertificates(&LBMetadata{DefaultCert: "used"}, true); err != nil {
				t.Fatal(err)
			}
			if fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate) {
				t.Fatal("applied read kept scheduling identical material")
			}
		})
	}
}

func TestAPICertificateReadFailureKeepsBaselineAndRetries(t *testing.T) {
	fetcher, value, _ := rotationFetcher(t)
	before := *fetcher.apiCerts["used"]
	bad := []func(string) (*config.Certificate, error){
		func(string) (*config.Certificate, error) { return nil, errors.New("unavailable") },
		func(string) (*config.Certificate, error) { return nil, nil },
		func(string) (*config.Certificate, error) { return &config.Certificate{Name: "used", Cert: "new"}, nil },
		func(string) (*config.Certificate, error) {
			return &config.Certificate{Name: "other", Cert: "new", Key: "key"}, nil
		},
	}
	for _, read := range bad {
		if fetcher.pollRancherCertificates(read) || *fetcher.apiCerts["used"] != before {
			t.Fatal("failed read changed usable certificate")
		}
	}
	value.Cert = "recovered"
	if !fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate) {
		t.Fatal("recovery was not retried")
	}
}

func TestAPICertificateMissingOrAmbiguousMaterialRejected(t *testing.T) {
	fetcher, _, _ := rotationFetcher(t)
	before := *fetcher.apiCerts["used"]
	for _, data := range [][]client.Certificate{nil, {{Name: "used", Key: "key"}}, {{Name: "other", Key: "key", Cert: "cert"}}, {{Name: "used", Key: "key", Cert: "cert"}, {Name: "used", Key: "key", Cert: "cert"}}} {
		fetcher.Client.Certificate = rotationCertificates{list: func(*client.ListOpts) (*client.CertificateCollection, error) {
			return &client.CertificateCollection{Data: data}, nil
		}}
		if _, err := fetcher.FetchRancherCertificate("used"); err == nil {
			t.Fatal("missing/ambiguous material accepted")
		}
		if *fetcher.apiCerts["used"] != before {
			t.Fatal("bad material replaced the baseline")
		}
	}
}

func TestAPICertificateWatchTracksOnlyCurrentReferences(t *testing.T) {
	fetcher, _, _ := rotationFetcher(t)
	fetcher.trackRancherCertificateNames(&LBMetadata{DefaultCert: "used", Certs: []string{"used", "new"}})
	var queried []string
	fetcher.pollRancherCertificates(func(name string) (*config.Certificate, error) {
		queried = append(queried, name)
		return fetcher.apiCerts[name], nil
	})
	if !reflect.DeepEqual(queried, []string{"used"}) {
		t.Fatal("unadopted or unreferenced secret was queried")
	}
	fetcher.trackRancherCertificateNames(&LBMetadata{})
	if fetcher.pollRancherCertificates(func(string) (*config.Certificate, error) { t.Fatal("removed reference queried"); return nil, nil }) {
		t.Fatal("removed reference scheduled apply")
	}
}

func TestAPICertificateRotationSchedulesExistingApplyQueue(t *testing.T) {
	fetcher, value, calls := rotationFetcher(t)
	value.Cert = "rotated"
	stop := make(chan struct{})
	scheduled := 0
	fetcher.LookForCertUpdates(func(string) { scheduled++; close(stop) }, stop)
	if scheduled != 1 || *calls != 2 {
		t.Fatal("rotation did not schedule exactly one normal apply")
	}
}

func TestAPICertificateWatcherStopsWithoutReadingOrScheduling(t *testing.T) {
	fetcher, _, calls := rotationFetcher(t)
	stop := make(chan struct{})
	close(stop)
	fetcher.LookForCertUpdates(func(string) { t.Fatal("stopped watcher scheduled apply") }, stop)
	if *calls != 1 {
		t.Fatal("stopped watcher queried API")
	}
}

func TestAPICertificatePollConcurrentReferenceRemoval(t *testing.T) {
	fetcher, _, _ := rotationFetcher(t)
	started, proceed, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		fetcher.pollRancherCertificates(func(string) (*config.Certificate, error) {
			close(started)
			<-proceed
			return &config.Certificate{Name: "used", Key: "new", Cert: "new"}, nil
		})
	}()
	<-started
	fetcher.trackRancherCertificateNames(&LBMetadata{})
	close(proceed)
	<-finished
	if len(fetcher.apiCerts) != 0 {
		t.Fatal("late poll resurrected a removed reference")
	}
}

func TestAPICertificateConcurrentFetchAndPoll(t *testing.T) {
	fetcher, _, _ := rotationFetcher(t)
	// All API responses are immutable; exercise only the fetcher's shared state.
	fetcher.Client.Certificate = rotationCertificates{list: func(*client.ListOpts) (*client.CertificateCollection, error) {
		return &client.CertificateCollection{Data: []client.Certificate{{Name: "used", Key: "key-a", Cert: "cert-a", CertChain: "chain-a"}}}, nil
	}}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if _, err := fetcher.FetchCertificates(&LBMetadata{DefaultCert: "used"}, true); err != nil {
					t.Error(err)
				}
				fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate)
			}
		}()
	}
	wg.Wait()
}
