package main

import "testing"

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("CF_API_TOKEN", "test-token")
	t.Setenv("CF_RECORDS", "")
	t.Setenv("CF_CHECK_INTERVAL", "")
	t.Setenv("CF_TTL", "")
	t.Setenv("CF_PROXIED", "")
	t.Setenv("CF_IP_URLS", "")
}

func TestLoadConfigFromEnvSingleRecordArray(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("CF_RECORDS", `[{"zone_id":"zone-1","record_name":"home.example.com","record_type":"a"}]`)

	config, err := loadConfigFromEnv()
	if err != nil {
		t.Fatalf("loadConfigFromEnv() error = %v", err)
	}
	if err := validateConfig(&config); err != nil {
		t.Fatalf("validateConfig() error = %v", err)
	}

	if config.APIToken != "test-token" {
		t.Fatalf("APIToken = %q, want test-token", config.APIToken)
	}
	if len(config.Records) != 1 {
		t.Fatalf("len(Records) = %d, want 1", len(config.Records))
	}
	record := config.Records[0]
	if record.ZoneID != "zone-1" {
		t.Errorf("ZoneID = %q, want zone-1", record.ZoneID)
	}
	if record.RecordName != "home.example.com" {
		t.Errorf("RecordName = %q, want home.example.com", record.RecordName)
	}
	if record.RecordType != "A" {
		t.Errorf("RecordType = %q, want A", record.RecordType)
	}
}

func TestLoadConfigFromEnvMultipleRecordsWithDefaults(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("CF_CHECK_INTERVAL", "120")
	t.Setenv("CF_TTL", "1")
	t.Setenv("CF_PROXIED", "false")
	t.Setenv("CF_IP_URLS", " https://ipv4.example.com , https://api.example.com ")
	t.Setenv("CF_RECORDS", `[
		{"zone_id":"zone-1","record_name":"home.example.com","record_type":"A"},
		{"zone_id":"zone-2","record_name":"nas.example.net","record_type":"AAAA","ttl":120,"proxied":true,"ip_urls":[" https://ipv6.example.com ",""]}
	]`)

	config, err := loadConfigFromEnv()
	if err != nil {
		t.Fatalf("loadConfigFromEnv() error = %v", err)
	}
	if err := validateConfig(&config); err != nil {
		t.Fatalf("validateConfig() error = %v", err)
	}

	if config.CheckIntervalSeconds != 120 {
		t.Errorf("CheckIntervalSeconds = %d, want 120", config.CheckIntervalSeconds)
	}
	if got, want := len(config.IPURLs), 2; got != want {
		t.Fatalf("len(IPURLs) = %d, want %d", got, want)
	}
	if config.IPURLs[0] != "https://ipv4.example.com" || config.IPURLs[1] != "https://api.example.com" {
		t.Errorf("IPURLs = %#v, want trimmed global URLs", config.IPURLs)
	}

	first := config.Records[0]
	if first.TTL == nil || *first.TTL != 1 {
		t.Fatalf("first.TTL = %v, want 1", first.TTL)
	}
	if first.Proxied == nil || *first.Proxied != false {
		t.Fatalf("first.Proxied = %v, want false", first.Proxied)
	}

	second := config.Records[1]
	if second.TTL == nil || *second.TTL != 120 {
		t.Fatalf("second.TTL = %v, want 120", second.TTL)
	}
	if second.Proxied == nil || *second.Proxied != true {
		t.Fatalf("second.Proxied = %v, want true", second.Proxied)
	}
	if got, want := len(second.IPURLs), 1; got != want {
		t.Fatalf("len(second.IPURLs) = %d, want %d", got, want)
	}
	if second.IPURLs[0] != "https://ipv6.example.com" {
		t.Errorf("second.IPURLs[0] = %q, want https://ipv6.example.com", second.IPURLs[0])
	}
}

func TestLoadConfigFromEnvRequiresRecords(t *testing.T) {
	setBaseEnv(t)

	_, err := loadConfigFromEnv()
	if err == nil {
		t.Fatal("loadConfigFromEnv() error = nil, want CF_RECORDS required error")
	}
}

func TestLoadConfigFromEnvRejectsInvalidRecordsJSON(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("CF_RECORDS", `[{`)

	_, err := loadConfigFromEnv()
	if err == nil {
		t.Fatal("loadConfigFromEnv() error = nil, want invalid JSON error")
	}
}

func TestValidateConfigRejectsMissingRequiredFields(t *testing.T) {
	tests := []struct {
		name   string
		config Config
	}{
		{
			name:   "missing api token",
			config: Config{Records: []RecordConfig{{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "A"}}},
		},
		{
			name:   "no records",
			config: Config{APIToken: "test-token"},
		},
		{
			name:   "missing zone",
			config: Config{APIToken: "test-token", Records: []RecordConfig{{RecordName: "home.example.com", RecordType: "A"}}},
		},
		{
			name:   "missing name",
			config: Config{APIToken: "test-token", Records: []RecordConfig{{ZoneID: "zone-1", RecordType: "A"}}},
		},
		{
			name:   "invalid type",
			config: Config{APIToken: "test-token", Records: []RecordConfig{{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "CNAME"}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateConfig(&tt.config); err == nil {
				t.Fatal("validateConfig() error = nil, want error")
			}
		})
	}
}

func TestValidateConfigRejectsInvalidTTL(t *testing.T) {
	for _, ttl := range []int{0, -1, 2, 59} {
		t.Run("ttl", func(t *testing.T) {
			config := Config{
				APIToken: "test-token",
				Records:  []RecordConfig{{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "A", TTL: &ttl}},
			}
			if err := validateConfig(&config); err == nil {
				t.Fatalf("validateConfig() error = nil, want error for ttl %d", ttl)
			}
		})
	}
}

func TestValidateConfigAcceptsValidTTL(t *testing.T) {
	for _, ttl := range []int{1, 60, 120} {
		t.Run("ttl", func(t *testing.T) {
			config := Config{
				APIToken: "test-token",
				Records:  []RecordConfig{{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "A", TTL: &ttl}},
			}
			if err := validateConfig(&config); err != nil {
				t.Fatalf("validateConfig() error = %v, want nil for ttl %d", err, ttl)
			}
		})
	}
}

func TestValidateConfigRejectsDuplicateRecords(t *testing.T) {
	config := Config{
		APIToken: "test-token",
		Records: []RecordConfig{
			{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "A"},
			{ZoneID: "zone-1", RecordName: "home.example.com", RecordType: "A"},
		},
	}

	if err := validateConfig(&config); err == nil {
		t.Fatal("validateConfig() error = nil, want duplicate error")
	}
}
