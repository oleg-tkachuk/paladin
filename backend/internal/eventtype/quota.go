package eventtype

// QuotaThresholdReached is emitted when a quota's usage reaches a configured
// percent of one of its caps.
const QuotaThresholdReached = "paladin.quota.threshold_reached"

// The resource names a quota event carries: a tenant's quota, and a bucket's
// under its owner, backend and name.
const (
	TenantQuotaResource = "tenants/%s/quota"
	BucketQuotaResource = "tenants/%s/buckets/%s/%s/quota"
)

// The scope a quota event's payload names.
const (
	QuotaScopeTenant = "tenant"
	QuotaScopeBucket = "bucket"
)

// The keys of a quota event's payload, beside PayloadTenantID and
// PayloadBackendID.
const (
	PayloadQuotaScope       = "scope"
	PayloadBucketName       = "bucket_name"
	PayloadCap              = "cap"
	PayloadThresholdPercent = "threshold_percent"
	PayloadUsed             = "used"
	PayloadLimit            = "limit"
	PayloadDay              = "day"
	// PayloadSeverity is what the dispatcher classifies an event by, when
	// its payload has it.
	PayloadSeverity = "severity"
)

// The values of PayloadSeverity.
const (
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)
