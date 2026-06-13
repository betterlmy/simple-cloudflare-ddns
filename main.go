package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Config holds all runtime configuration loaded from environment variables.
//
// Required:
//
//	CF_API_TOKEN      - Cloudflare API token
//	CF_RECORDS        - JSON array of DNS records
//
// Optional:
//
//	CF_CHECK_INTERVAL - Check interval in seconds (default 300)
//	CF_TTL            - Default DNS TTL in seconds for records that omit ttl
//	CF_PROXIED        - Default Cloudflare proxy setting for records that omit proxied
//	CF_IP_URLS        - Comma-separated list of default IP detection service URLs (default: built-in list)
type Config struct {
	APIToken             string
	CheckIntervalSeconds uint
	IPURLs               []string
	Records              []RecordConfig
}

// RecordConfig holds per-DNS-record configuration.
type RecordConfig struct {
	ZoneID     string   `json:"zone_id"`
	RecordName string   `json:"record_name"`
	RecordType string   `json:"record_type"`
	TTL        *int     `json:"ttl,omitempty"`
	Proxied    *bool    `json:"proxied,omitempty"`
	IPURLs     []string `json:"ip_urls,omitempty"`
}

// CloudflareError represents a single error from the Cloudflare API
type CloudflareError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e CloudflareError) Error() string {
	return fmt.Sprintf("code=%d message=%s", e.Code, e.Message)
}

// CloudflareResponse is used for GET dns_records (result is an array)   1
type CloudflareResponse struct {
	Success bool              `json:"success"`
	Errors  []CloudflareError `json:"errors"`
	Result  []DNSRecord       `json:"result"`
}

// CloudflareBaseResponse is used for PUT dns_records (result is a single object, ignored)
type CloudflareBaseResponse struct {
	Success bool              `json:"success"`
	Errors  []CloudflareError `json:"errors"`
}

// DNSRecord struct for DNS record
type DNSRecord struct {
	Id      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied *bool  `json:"proxied,omitempty"`
}

// updatePayload is the request body for Cloudflare DNS record updates
type updatePayload struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Proxied *bool  `json:"proxied,omitempty"`
}

var lastReqURLByKey = map[string]string{}

func main() {
	var runOnce bool
	flag.BoolVar(&runOnce, "once", false, "run once and exit")
	flag.Parse()

	config, err := loadConfigFromEnv()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}

	if err := validateConfig(&config); err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	if config.CheckIntervalSeconds == 0 {
		config.CheckIntervalSeconds = 300
		log.Printf("CF_CHECK_INTERVAL not set, using default %d seconds", config.CheckIntervalSeconds)
	}

	log.Println("DDNS client started...")
	log.Printf("Monitoring %d DNS record(s)", len(config.Records))
	for i, record := range config.Records {
		log.Printf("Record %d: %s %s zone=%s", i+1, record.RecordType, record.RecordName, record.ZoneID)
	}
	log.Printf("Check interval: %d seconds", config.CheckIntervalSeconds)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	ticker := time.NewTicker(time.Duration(config.CheckIntervalSeconds) * time.Second)
	defer ticker.Stop()

	runUpdate(&config)
	if runOnce {
		log.Print("Single run completed, program exiting.")
		return
	}

	times := 1
	for {
		select {
		case <-ticker.C:
			log.Printf("Scheduled check triggered %d ...\n", times)
			runUpdate(&config)
			times++
		case s := <-sigCh:
			log.Printf("Received signal %v, exiting.\n", s)
			return
		}
	}
}

// runUpdate is the core update logic
func runUpdate(config *Config) {
	log.Println("---------------------------------")
	log.Println("Starting IP address check...")

	successCount := 0
	failureCount := 0
	for i, record := range config.Records {
		log.Printf("Checking record %d/%d: %s (%s)", i+1, len(config.Records), record.RecordName, record.RecordType)
		if err := runRecordUpdate(config, record); err != nil {
			failureCount++
			log.Printf("Error: Failed to update %s (%s): %v", record.RecordName, record.RecordType, err)
			continue
		}
		successCount++
	}
	log.Printf("Update cycle completed: %d succeeded, %d failed", successCount, failureCount)
	log.Println("---------------------------------")
}

func runRecordUpdate(config *Config, recordConfig RecordConfig) error {
	effectiveIPURLs := config.IPURLs
	if len(recordConfig.IPURLs) > 0 {
		effectiveIPURLs = recordConfig.IPURLs
	}

	publicIP, err := getPublicIP(recordConfig.RecordType, effectiveIPURLs, recordCacheKey(recordConfig))
	if err != nil {
		return fmt.Errorf("failed to get public IP: %w", err)
	}
	log.Printf("Current public IP for %s (%s): %s", recordConfig.RecordName, recordConfig.RecordType, publicIP)

	record, err := getDNSRecord(config, recordConfig)
	if err != nil {
		return fmt.Errorf("failed to get Cloudflare DNS record: %w", err)
	}
	log.Printf("Cloudflare record IP for %s (%s): %s", recordConfig.RecordName, recordConfig.RecordType, record.Content)

	if publicIP == record.Content {
		log.Printf("IP address unchanged for %s (%s), no update needed.", recordConfig.RecordName, recordConfig.RecordType)
		return nil
	}

	log.Printf("IP address for %s (%s) changed from %s to %s. Updating...", recordConfig.RecordName, recordConfig.RecordType, record.Content, publicIP)
	if err := updateDNSRecord(config, recordConfig, record, publicIP); err != nil {
		return fmt.Errorf("failed to update DNS record: %w", err)
	}
	log.Printf("DNS record %s (%s) updated successfully!", recordConfig.RecordName, recordConfig.RecordType)
	return nil
}

// loadConfigFromEnv reads all configuration from environment variables.
func loadConfigFromEnv() (Config, error) {
	var config Config

	config.APIToken = strings.TrimSpace(os.Getenv("CF_API_TOKEN"))

	if v := os.Getenv("CF_CHECK_INTERVAL"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return config, fmt.Errorf("invalid CF_CHECK_INTERVAL %q: %w", v, err)
		}
		config.CheckIntervalSeconds = uint(n)
	}

	var defaultTTL *int
	if v := os.Getenv("CF_TTL"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return config, fmt.Errorf("invalid CF_TTL %q: %w", v, err)
		}
		defaultTTL = &n
	}
	var defaultProxied *bool
	if v := os.Getenv("CF_PROXIED"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return config, fmt.Errorf("invalid CF_PROXIED %q (use true or false): %w", v, err)
		}
		defaultProxied = &b
	}
	if v := os.Getenv("CF_IP_URLS"); v != "" {
		config.IPURLs = parseCommaSeparatedList(v)
	}

	v := strings.TrimSpace(os.Getenv("CF_RECORDS"))
	if v == "" {
		return config, fmt.Errorf("CF_RECORDS is required")
	}
	if err := json.Unmarshal([]byte(v), &config.Records); err != nil {
		return config, fmt.Errorf("invalid CF_RECORDS JSON: %w", err)
	}
	for i := range config.Records {
		applyRecordDefaults(&config.Records[i], defaultTTL, defaultProxied)
	}

	return config, nil
}

func applyRecordDefaults(record *RecordConfig, defaultTTL *int, defaultProxied *bool) {
	record.ZoneID = strings.TrimSpace(record.ZoneID)
	record.RecordName = strings.TrimSpace(record.RecordName)
	record.RecordType = strings.ToUpper(strings.TrimSpace(record.RecordType))
	record.IPURLs = normalizeURLList(record.IPURLs)
	if record.TTL == nil {
		record.TTL = defaultTTL
	}
	if record.Proxied == nil {
		record.Proxied = defaultProxied
	}
}

func parseCommaSeparatedList(value string) []string {
	return normalizeURLList(strings.Split(value, ","))
}

func normalizeURLList(values []string) []string {
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}

// validateConfig checks that required fields are present and valid
func validateConfig(config *Config) error {
	if config.APIToken == "" {
		return fmt.Errorf("CF_API_TOKEN is required")
	}
	if len(config.Records) == 0 {
		return fmt.Errorf("CF_RECORDS must contain at least one DNS record")
	}

	seen := make(map[string]struct{}, len(config.Records))
	for i, record := range config.Records {
		if record.ZoneID == "" {
			return fmt.Errorf("record %d: zone_id is required", i+1)
		}
		if record.RecordName == "" {
			return fmt.Errorf("record %d: record_name is required", i+1)
		}
		if record.RecordType != "A" && record.RecordType != "AAAA" {
			return fmt.Errorf("record %d: record_type must be 'A' or 'AAAA', got %q", i+1, record.RecordType)
		}
		if record.TTL != nil && *record.TTL != 1 && *record.TTL < 60 {
			return fmt.Errorf("record %d: ttl must be 1 for automatic or at least 60, got %d", i+1, *record.TTL)
		}

		key := recordCacheKey(record)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate DNS record: %s (%s) in zone %s", record.RecordName, record.RecordType, record.ZoneID)
		}
		seen[key] = struct{}{}
	}
	return nil
}

// getPublicIP gets public IP from external services
func getPublicIP(recordType string, customURLs []string, cacheKey string) (string, error) {
	var urls []string
	if len(customURLs) > 0 {
		urls = customURLs
	} else {
		switch recordType {
		case "AAAA":
			urls = []string{
				"https://ipv6.icanhazip.com",
				"https://ifconfig.co/ip?v=6",
				"https://api6.ipify.org",
			}
		default:
			urls = []string{
				"https://ipv4.icanhazip.com",
				"https://ifconfig.co/ip?v=4",
				"https://api.ipify.org",
			}
		}
	}

	client := &http.Client{Timeout: 5 * time.Second}
	lastReqURL := lastReqURLByKey[cacheKey]

	if lastReqURL != "" {
		if ip := httpGetIP(lastReqURL, recordType, client); ip != "" {
			log.Printf("Successfully got IP using last service: %s", lastReqURL)
			return ip, nil
		}
	}

	for _, url := range urls {
		if url == lastReqURL {
			continue
		}
		if ip := httpGetIP(url, recordType, client); ip != "" {
			lastReqURLByKey[cacheKey] = url
			log.Printf("Successfully got IP using service: %s", url)
			return ip, nil
		}
		log.Printf("Service %s failed to get IP, trying next...", url)
		time.Sleep(1 * time.Second)
	}
	return "", fmt.Errorf("all IP services failed or IP doesn't match record type")
}

func httpGetIP(url, recordType string, client *http.Client) string {
	resp, err := client.Get(url)
	if err != nil {
		log.Printf("Cannot access %s, trying next...", url)
		return ""
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		return ""
	}
	ip := string(bytes.TrimSpace(body))
	if isValidIPForType(ip, recordType) {
		return ip
	}
	return ""
}

func isValidIPForType(ip, recordType string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	if recordType == "AAAA" {
		return parsed.To4() == nil
	}
	return parsed.To4() != nil
}

// getDNSRecord gets specified DNS record information from Cloudflare
func getDNSRecord(config *Config, recordConfig RecordConfig) (DNSRecord, error) {
	var record DNSRecord
	apiURL, err := url.Parse(fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records", recordConfig.ZoneID))
	if err != nil {
		return record, err
	}
	query := apiURL.Query()
	query.Set("type", recordConfig.RecordType)
	query.Set("name", recordConfig.RecordName)
	apiURL.RawQuery = query.Encode()

	req, err := http.NewRequest("GET", apiURL.String(), nil)
	if err != nil {
		return record, err
	}
	req.Header.Set("Authorization", "Bearer "+config.APIToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "cf-ddns/1.0")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return record, err
	}
	defer resp.Body.Close()

	var cfResp CloudflareResponse
	if err := json.NewDecoder(resp.Body).Decode(&cfResp); err != nil {
		return record, err
	}
	if !cfResp.Success {
		return record, fmt.Errorf("cloudflare API error: %v", cfResp.Errors)
	}
	if len(cfResp.Result) == 0 {
		return record, fmt.Errorf("DNS record not found: %s", recordConfig.RecordName)
	}
	return cfResp.Result[0], nil
}

// updateDNSRecord updates DNS record on Cloudflare
func updateDNSRecord(config *Config, recordConfig RecordConfig, existing DNSRecord, ip string) error {
	apiURL := fmt.Sprintf("https://api.cloudflare.com/client/v4/zones/%s/dns_records/%s", recordConfig.ZoneID, existing.Id)

	ttl := existing.TTL
	if recordConfig.TTL != nil {
		ttl = *recordConfig.TTL
	} else if ttl == 0 {
		ttl = 1
	}

	proxied := existing.Proxied
	if recordConfig.Proxied != nil {
		proxied = recordConfig.Proxied
	}

	payload := updatePayload{
		Type:    recordConfig.RecordType,
		Name:    recordConfig.RecordName,
		Content: ip,
		TTL:     ttl,
		Proxied: proxied,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequest("PUT", apiURL, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+config.APIToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "cf-ddns/1.0")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var cfResp CloudflareBaseResponse
	if err := json.NewDecoder(resp.Body).Decode(&cfResp); err != nil {
		return err
	}
	if !cfResp.Success {
		return fmt.Errorf("cloudflare API update failed: %v", cfResp.Errors)
	}
	return nil
}

func recordCacheKey(record RecordConfig) string {
	return record.ZoneID + "|" + record.RecordName + "|" + record.RecordType
}
