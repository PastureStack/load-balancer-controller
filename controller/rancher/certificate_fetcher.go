package rancher

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/PastureStack/load-balancer-controller/config"
	"github.com/PastureStack/load-balancer-controller/internal/metadata"
	"github.com/PastureStack/load-balancer-controller/internal/rancherclient/v2"
	log "github.com/sirupsen/logrus"
)

const (
	DefaultCertName = "fullchain.pem"
	DefaultKeyName  = "privkey.pem"
)

type CertificateFetcher interface {
	FetchCertificates(lbMeta *LBMetadata, isDefaultCert bool) ([]*config.Certificate, error)
	UpdateEndpoints(lbSvc *metadata.Service, eps []client.PublicEndpoint) error
	LookForCertUpdates(do func(string), stop <-chan struct{})
}

type RCertificateFetcher struct {
	Client *client.RancherClient

	CertDir        string
	DefaultCertDir string

	CertsCache  map[string]*config.Certificate //cert name (sub dir name) -> cert
	DefaultCert *config.Certificate

	tempCertsMap        map[string]*config.Certificate //cert name (sub dir name) -> cert
	updateCheckInterval int
	forceUpdateInterval float64

	mu *sync.RWMutex

	CertName string
	KeyName  string

	initPollDone bool
	initPollMu   *sync.RWMutex

	apiCertMu sync.Mutex
	apiCerts  map[string]*config.Certificate
}

func (fetcher *RCertificateFetcher) checkIfInitPollDone() bool {
	isDone := false

	fetcher.initPollMu.RLock()
	isDone = fetcher.initPollDone
	fetcher.initPollMu.RUnlock()

	return isDone
}

func (fetcher *RCertificateFetcher) setInitPollDone() {
	fetcher.initPollMu.Lock()
	fetcher.initPollDone = true
	fetcher.initPollMu.Unlock()
}

func (fetcher *RCertificateFetcher) FetchCertificates(lbMeta *LBMetadata, isDefaultCert bool) ([]*config.Certificate, error) {
	// fetch certificates either from mounted certDir or from cattle
	var certs []*config.Certificate
	var defaultCert *config.Certificate

	if fetcher.CertDir != "" || fetcher.DefaultCertDir != "" {
		for {
			if fetcher.checkIfInitPollDone() {
				if isDefaultCert {
					if fetcher.DefaultCertDir != "" {
						log.Debugf("Found defaultCertDir label %v", fetcher.DefaultCertDir)
						defaultCert = fetcher.ReadDefaultCertificate(fetcher.DefaultCertDir)
						if defaultCert != nil {
							certs = append(certs, defaultCert)
						}
					}
				} else {
					//read all the certificates from the mounted certDir
					if fetcher.CertDir != "" {
						log.Debugf("Found certDir label %v", fetcher.CertDir)
						certsFromDir := fetcher.ReadAllCertificatesFromDir(fetcher.CertDir)
						certs = append(certs, certsFromDir...)
					}
				}
				break
			} else {
				log.Debugf("Waiting for InitPollDone()")
				time.Sleep(time.Duration(2) * time.Second)
			}
		}
	} else {
		fetcher.trackRancherCertificateNames(lbMeta)
		if !isDefaultCert {
			for _, certName := range lbMeta.Certs {
				cert, err := fetcher.FetchRancherCertificate(certName)
				if err != nil {
					return nil, err
				}
				certs = append(certs, cert)
			}
		} else {
			if lbMeta.DefaultCert != "" {
				var err error
				defaultCert, err = fetcher.FetchRancherCertificate(lbMeta.DefaultCert)
				if err != nil {
					return nil, err
				}

				if defaultCert != nil {
					certs = append(certs, defaultCert)
				}
			}
		}
	}
	return certs, nil
}

func (fetcher *RCertificateFetcher) FetchRancherCertificate(certName string) (*config.Certificate, error) {
	cert, err := fetcher.fetchRancherCertificate(certName)
	if err == nil && cert != nil {
		fetcher.apiCertMu.Lock()
		if _, tracked := fetcher.apiCerts[certName]; tracked {
			copy := *cert
			fetcher.apiCerts[certName] = &copy
		}
		fetcher.apiCertMu.Unlock()
	}
	return cert, err
}

func (fetcher *RCertificateFetcher) fetchRancherCertificate(certName string) (*config.Certificate, error) {
	if certName == "" {
		return nil, nil
	}
	opts := client.NewListOpts()
	opts.Filters["name"] = certName
	opts.Filters["removed_null"] = "1"

	certs, err := fetcher.Client.Certificate.List(opts)
	if err != nil {
		return nil, fmt.Errorf("Coudln't get certificate by name [%s]. Error: %#v", certName, err)
	}
	if len(certs.Data) != 1 {
		return nil, fmt.Errorf("expected one active certificate named %q", certName)
	}
	cert := certs.Data[0]
	if cert.Name != certName || strings.TrimSpace(cert.Cert) == "" || strings.TrimSpace(cert.Key) == "" {
		return nil, fmt.Errorf("certificate %q is incomplete", certName)
	}
	certWithChain := fmt.Sprintf("%s\n%s", cert.Cert, cert.CertChain)
	return &config.Certificate{
		Name: cert.Name,
		Key:  cert.Key,
		Cert: certWithChain,
	}, nil
}

// Track only the certificates referenced by this LB, never the environment's
// complete secret inventory. Values stay in memory and are never logged.
func (fetcher *RCertificateFetcher) trackRancherCertificateNames(meta *LBMetadata) {
	fetcher.apiCertMu.Lock()
	defer fetcher.apiCertMu.Unlock()
	next := make(map[string]*config.Certificate)
	names := append([]string{meta.DefaultCert}, meta.Certs...)
	for _, name := range names {
		if name != "" {
			next[name] = fetcher.apiCerts[name]
		}
	}
	fetcher.apiCerts = next
}

// A failed/incomplete read cannot replace a usable certificate or acknowledge a
// change. FetchCertificates refreshes the baseline on the normal apply path.
func (fetcher *RCertificateFetcher) pollRancherCertificates(read func(string) (*config.Certificate, error)) bool {
	fetcher.apiCertMu.Lock()
	previous := make(map[string]config.Certificate)
	for name, cert := range fetcher.apiCerts {
		if cert != nil {
			previous[name] = *cert
		}
	}
	fetcher.apiCertMu.Unlock()
	changed := false
	for name, before := range previous {
		after, err := read(name)
		if err != nil || after == nil || after.Name != name || after.Key == "" || after.Cert == "" {
			return false
		}
		changed = changed || before != *after
	}
	return changed
}

func (fetcher *RCertificateFetcher) UpdateEndpoints(lbSvc *metadata.Service, eps []client.PublicEndpoint) error {
	opts := client.NewListOpts()
	opts.Filters["uuid"] = lbSvc.UUID
	opts.Filters["removed_null"] = "1"
	lbs, err := listLoadBalancerServices(fetcher.Client, opts)
	if err != nil {
		return fmt.Errorf("could not get LB service by uuid [%s]. Error: %#v", lbSvc.UUID, err)
	}
	if len(lbs) == 0 {
		log.Infof("Failed to find lb by uuid %s", lbSvc.UUID)
		return nil
	}
	lb := lbs[0]

	toUpdate := make(map[string]interface{})
	toUpdate["publicEndpoints"] = eps
	log.Infof("Updating load balancer [%s] in stack [%s] with the new public endpoints [%v] ", lbSvc.Name, lbSvc.StackName, eps)
	if _, err := fetcher.Client.LoadBalancerService.Update(&lb, toUpdate); err != nil {
		return fmt.Errorf("failed to update load balancer [%s] in stack [%s]. Error: %#v", lbSvc.Name, lbSvc.StackName, err)
	}
	return nil
}

func listLoadBalancerServices(rancherClient *client.RancherClient, opts *client.ListOpts) ([]client.LoadBalancerService, error) {
	page, err := rancherClient.LoadBalancerService.List(opts)
	if err != nil {
		return nil, fmt.Errorf("could not list load-balancer services: %w", err)
	}
	all := append([]client.LoadBalancerService(nil), page.Data...)
	for page.Pagination.Partial {
		page, err = page.Next()
		if err != nil {
			return nil, fmt.Errorf("could not fetch the next load-balancer service page: %w", err)
		}
		all = append(all, page.Data...)
	}
	return all, nil
}

func (fetcher *RCertificateFetcher) ReadAllCertificatesFromDir(certDir string) []*config.Certificate {
	var certs []*config.Certificate

	fetcher.mu.RLock()
	for _, value := range fetcher.CertsCache {
		certs = append(certs, value)
	}
	fetcher.mu.RUnlock()

	return certs
}

func (fetcher *RCertificateFetcher) ReadDefaultCertificate(defaultCertDir string) *config.Certificate {
	var currentDefCert *config.Certificate

	fetcher.mu.RLock()
	currentDefCert = fetcher.DefaultCert
	fetcher.mu.RUnlock()

	return currentDefCert
}

func (fetcher *RCertificateFetcher) LookForCertUpdates(doOnUpdate func(string), stop <-chan struct{}) {
	interval := fetcher.updateCheckInterval
	if interval <= 0 {
		interval = 30
	}
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()
	lastUpdated := time.Now()
	for {
		select {
		case <-stop:
			return
		default:
		}
		log.Debugf("Start --- LookForCertUpdates polling cert dir %v and default cert dir %v", fetcher.CertDir, fetcher.DefaultCertDir)
		log.Debugf("lastUpdated %v", lastUpdated)

		forceUpdate := time.Since(lastUpdated).Seconds() >= fetcher.forceUpdateInterval
		if forceUpdate {
			log.Infof("LookForCertUpdates: Executing force update as certs in cache have not been updated in: %v seconds", fetcher.forceUpdateInterval)
		}

		changed := false
		if fetcher.CertDir != "" || fetcher.DefaultCertDir != "" {
			changed = fetcher.pollCertificateDirectories(forceUpdate)
		} else {
			changed = fetcher.pollRancherCertificates(fetcher.fetchRancherCertificate)
		}
		if changed {
			select {
			case <-stop:
				return
			default:
			}
			//scheduleApplyConfig
			doOnUpdate("")
			lastUpdated = time.Now()
		}

		log.Debug("Done --- LookForCertUpdates poll")
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
	}
}

func (fetcher *RCertificateFetcher) pollCertificateDirectories(forceUpdate bool) bool {
	certsUpdated := false

	if fetcher.CertDir != "" {
		fetcher.tempCertsMap = make(map[string]*config.Certificate)
		err := filepath.Walk(fetcher.CertDir, fetcher.readCertificate)
		if err != nil {
			log.Errorf("LookForCertUpdates: Error %v reading certs from cert dir  %v", err, fetcher.CertDir)
		} else if forceUpdate || !reflect.DeepEqual(fetcher.CertsCache, fetcher.tempCertsMap) {
			if forceUpdate {
				log.Infof("LookForCertUpdates: Force Update triggered, updating the cache from cert dir %v", fetcher.CertDir)
			} else {
				log.Infof("LookForCertUpdates: Found an update in cert dir %v, updating the cache", fetcher.CertDir)
			}
			fetcher.mu.Lock()
			fetcher.CertsCache = make(map[string]*config.Certificate)
			for certPath, newCert := range fetcher.tempCertsMap {
				fetcher.CertsCache[certPath] = newCert
				log.Debugf("LookForCertUpdates: Cert is reloaded in cache : %v", newCert.Name)
			}
			fetcher.mu.Unlock()
			certsUpdated = true
		}
	}

	if fetcher.DefaultCertDir != "" {
		fetcher.tempCertsMap = make(map[string]*config.Certificate)
		err := filepath.Walk(fetcher.DefaultCertDir, fetcher.readCertificate)
		if err != nil {
			log.Errorf("LookForCertUpdates: Error %v reading default cert from dir  %v", err, fetcher.DefaultCertDir)
		} else {
			var defaultCert *config.Certificate
			for _, cert := range fetcher.tempCertsMap {
				defaultCert = cert
			}
			if forceUpdate || !reflect.DeepEqual(fetcher.DefaultCert, defaultCert) {
				fetcher.mu.Lock()
				fetcher.DefaultCert = defaultCert
				fetcher.mu.Unlock()
				certsUpdated = true
			}
		}
	}

	if !fetcher.checkIfInitPollDone() {
		fetcher.setInitPollDone()
	}
	return certsUpdated
}

func (fetcher *RCertificateFetcher) readCertificate(path string, f os.FileInfo, err error) error {
	if f != nil && f.IsDir() {
		if err != nil {
			return fmt.Errorf("Error while walking dir [%v]. Error: %v", path, err)
		}
		log.Debugf("Walking dir %v", path)
		isCertFound := false
		isKeyFound := false
		cert := config.Certificate{}
		cert.Name = f.Name()
		files, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, file := range files {
			if !file.IsDir() {
				contentBytes, err := fetcher.evaluatueLinkAndReadFile(path, file.Name())
				if err != nil {
					log.Errorf("Error while reading file [%v]. Error: %v", file.Name(), err)
				} else {
					if file.Name() == fetcher.CertName {
						isCertFound = true
						cert.Cert = string(*contentBytes)
					} else if file.Name() == fetcher.KeyName {
						isKeyFound = true
						cert.Key = string(*contentBytes)
					}
				}
			}
		}
		if isCertFound && isKeyFound {
			fetcher.tempCertsMap[path] = &cert
		} else if isCertFound || isKeyFound {
			log.Warnf("Skipping incomplete cert found under dir [%v], [isCertFound %v] [isKeyFound %v]", path, isCertFound, isKeyFound)
		}
	}
	return nil
}

func (fetcher *RCertificateFetcher) evaluatueLinkAndReadFile(relativePath string, fileName string) (*[]byte, error) {
	filePath := filepath.Join(relativePath, fileName)

	absFilePath, err := filepath.Abs(filePath)
	if err != nil {
		return nil, fmt.Errorf("Error forming path to file %s, error: %v", filePath, err)
	}

	_, err = os.Lstat(absFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("File %s does not exist", absFilePath)
		}
		return nil, fmt.Errorf("Error inspecting file %s: %v", absFilePath, err)
	}

	// Resolve the complete path even when the final file is not itself a
	// symlink. A symlink in any parent directory must not escape the configured
	// certificate root.
	targetPath, err := filepath.EvalSymlinks(absFilePath)
	if err != nil {
		return nil, fmt.Errorf("Error resolving file %s: %v", absFilePath, err)
	}
	if !fetcher.pathIsWithinConfiguredRoot(absFilePath, targetPath) {
		return nil, fmt.Errorf("File %s resolves outside its configured certificate directory", absFilePath)
	}

	// Read only the fully resolved, root-validated target.
	return fetcher.readFile(targetPath)
}

func (fetcher *RCertificateFetcher) readFile(filePath string) (*[]byte, error) {
	contentBytes, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("Error reading file %s, error: %v", filePath, err)
	}
	return &contentBytes, nil
}

func (fetcher *RCertificateFetcher) pathIsWithinConfiguredRoot(sourcePath, targetPath string) bool {
	for _, configuredRoot := range []string{fetcher.CertDir, fetcher.DefaultCertDir} {
		if configuredRoot == "" {
			continue
		}
		rootPath, err := filepath.Abs(configuredRoot)
		if err != nil || !pathIsWithinRoot(rootPath, sourcePath) {
			continue
		}
		resolvedRoot, err := filepath.EvalSymlinks(rootPath)
		if err != nil {
			return false
		}
		return pathIsWithinRoot(resolvedRoot, targetPath)
	}
	return false
}

func pathIsWithinRoot(rootPath, candidatePath string) bool {
	relativePath, err := filepath.Rel(filepath.Clean(rootPath), filepath.Clean(candidatePath))
	if err != nil || filepath.IsAbs(relativePath) {
		return false
	}
	return relativePath != ".." && !strings.HasPrefix(relativePath, ".."+string(os.PathSeparator))
}
