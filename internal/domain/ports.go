package domain

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

var (
	ErrNotFound = errors.New("domain: not found")
	ErrConflict = errors.New("domain: conflict")
)

type Clock interface {
	Now() time.Time
}

type RawTokenGenerator interface {
	NewRawToken() ([]byte, error)
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, encoded string) (match, needsRehash bool, err error)
}

type TokenSigner interface {
	Sign(userID ID, role Role, ttl time.Duration) (string, error)
}

type UserRepository interface {
	Create(ctx context.Context, u User) error
	FindByEmail(ctx context.Context, email string) (User, error)
	FindByID(ctx context.Context, id ID) (User, error)
	UpdateProfile(ctx context.Context, id ID, name, phone *string, at time.Time) error
	UpdatePasswordHash(ctx context.Context, id ID, hash string, at time.Time) error
}

type RefreshTokenRepository interface {
	Create(ctx context.Context, t RefreshToken) error
	FindByHash(ctx context.Context, hash []byte) (RefreshToken, error)
	Rotate(ctx context.Context, parent, child RefreshToken) error
	RevokeFamily(ctx context.Context, familyID ID, at time.Time) (int, error)
	ListByUser(ctx context.Context, userID ID) ([]RefreshToken, error)
	RevokeByUser(ctx context.Context, userID, tokenID ID, at time.Time) error
}

type AddressRepository interface {
	ListByUser(ctx context.Context, userID ID) ([]Address, error)
	Create(ctx context.Context, a Address) error
	FindByID(ctx context.Context, id ID) (Address, error)
}

type AuditEntry struct {
	Actor      ID
	Action     string
	EntityType string
	EntityID   string
	Before     []byte
	After      []byte
	IP         netip.Addr
	At         time.Time
}

type AuditLog interface {
	Append(ctx context.Context, e AuditEntry) error
}

type LockoutStore interface {
	Backoff(ctx context.Context, userID ID, ipPrefix string) (time.Duration, error)
	RecordFailedAttempt(ctx context.Context, userID ID, ipPrefix string) (time.Duration, error)
	Reset(ctx context.Context, userID ID, ipPrefix string) error
}

type ListFilters struct {
	CategoryID string
	Query      string
	MinPrice   int64
	MaxPrice   int64
	InStock    bool
	Sort       string // newest (default), price_asc, price_desc, name_asc
	Offset     int    // used for non-time-ordered sorts
}

type ProductRepository interface {
	Create(ctx context.Context, p Product) error
	GetByID(ctx context.Context, id ID) (Product, error)
	Update(ctx context.Context, p Product) error
	Delete(ctx context.Context, id ID, at time.Time) error
	List(ctx context.Context, filters ListFilters, limit int, cursor time.Time) ([]Product, error)
}

type CategoryRepository interface {
	Create(ctx context.Context, c Category) error
	List(ctx context.Context) ([]Category, error)
}

type InventoryRepository interface {
	AdjustStock(ctx context.Context, m StockMovement) error
	Create(ctx context.Context, inv Inventory) error
	ListLowStock(ctx context.Context) ([]Inventory, error)
}

type CacheObserver interface {
	Hit()
	Miss()
}

type Cache interface {
	GetOrFetch(ctx context.Context, key string, ttl time.Duration, fetchFn func() ([]byte, error)) ([]byte, error)
	Delete(ctx context.Context, keys ...string) error
	DeletePrefix(ctx context.Context, prefix string) error
}

type OutboxEvent struct {
	ID            ID
	AggregateType string
	AggregateID   ID
	EventType     string
	SchemaVersion int
	Payload       []byte
	TraceContext  string
	Attempts      int
	LastError     string
	CreatedAt     time.Time
}

// EffectiveSchemaVersion returns the event's schema version, treating the
// zero value as version 1. Events created before Sprint 8 did not carry the
// field, and the database default has always been 1.
func (e OutboxEvent) EffectiveSchemaVersion() int {
	if e.SchemaVersion <= 0 {
		return 1
	}
	return e.SchemaVersion
}

type OutboxRepository interface {
	Create(ctx context.Context, e OutboxEvent) error
	FetchPending(ctx context.Context, limit int) ([]OutboxEvent, error)
	MarkPublished(ctx context.Context, id ID) error
	MarkRetry(ctx context.Context, id ID, reason string, nextAttemptAt time.Time) error
	MarkDead(ctx context.Context, id ID, reason string) error
	FetchPublishedInRange(ctx context.Context, from, to time.Time, limit int) ([]OutboxEvent, error)
	DeletePublishedBefore(ctx context.Context, cutoff time.Time) (int64, error)
	OldestPending(ctx context.Context) (time.Time, error)
}

type EventPublisher interface {
	Publish(ctx context.Context, event OutboxEvent) error
}

type CartRepository interface {
	GetActiveByUser(ctx context.Context, userID ID) (Cart, error)
	Create(ctx context.Context, c Cart) error
	Update(ctx context.Context, c Cart) error
}

type CheckoutRepository interface {
	Execute(ctx context.Context, cartID ID, o *Order, idempotencyKey string) error
}

type OrderRepository interface {
	Create(ctx context.Context, o *Order, idempotencyKey string) error
	GetByID(ctx context.Context, id ID) (*Order, error)
	UpdateStatus(ctx context.Context, o *Order) error
	Cancel(ctx context.Context, o *Order) error
	ListByUser(ctx context.Context, userID ID) ([]*Order, error)
	ListExpiredPending(ctx context.Context, before time.Time, limit int) ([]*Order, error)
}

type IdempotencyRecord struct {
	Status int
	Body   []byte
	Hash   []byte
}

type IdempotencyRepository interface {
	Get(ctx context.Context, userID ID, key string) (IdempotencyRecord, error)
	Lock(ctx context.Context, userID ID, key string, requestHash []byte) error
	Save(ctx context.Context, userID ID, key string, status int, body []byte) error
	Delete(ctx context.Context, userID ID, key string) error
}

type ProcessedEventRepository interface {
	IsProcessed(ctx context.Context, consumer string, eventID ID) (bool, error)
	MarkProcessed(ctx context.Context, consumer string, eventID ID) error
}

type StreamMessage struct {
	ID    string
	Event OutboxEvent
}

type StreamReader interface {
	ReadGroup(ctx context.Context, group, consumer string, count int, block time.Duration) ([]StreamMessage, error)
	Ack(ctx context.Context, group string, msgID string) error
	MoveToDLQ(ctx context.Context, group string, msg StreamMessage, reason string) error
	ReclaimStale(ctx context.Context, group, consumer string, minIdle time.Duration) ([]StreamMessage, error)
}

type EventHandler interface {
	Handle(ctx context.Context, event OutboxEvent) error
}

// TaxInvoiceProvider issues statutory invoices and credit notes. It is an
// asynchronous side effect: checkout, payment confirmation, and refund
// completion never call it directly.
type TaxInvoiceProvider interface {
	Name() string
	IssueSale(ctx context.Context, inv SaleInvoice) (IssuedInvoice, error)
	IssueCreditNote(ctx context.Context, cn CreditNote) (IssuedInvoice, error)
	Status(ctx context.Context, ref string) (IssuedInvoice, error)
}

// TaxInvoiceRepository persists the tax-invoice state machine. MarkIssued and
// MarkFailed also update the owning order's etims_status projection.
type TaxInvoiceRepository interface {
	Create(ctx context.Context, inv *TaxInvoice) error
	GetByID(ctx context.Context, id ID) (*TaxInvoice, error)
	GetByOrderKind(ctx context.Context, orderID ID, kind TaxInvoiceKind) (*TaxInvoice, error)
	GetByRefund(ctx context.Context, refundID ID) (*TaxInvoice, error)
	List(ctx context.Context, filter TaxInvoiceFilter, limit int, cursor time.Time) ([]*TaxInvoice, error)
	ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*TaxInvoice, error)
	MarkIssued(ctx context.Context, inv *TaxInvoice) error
	MarkFailed(ctx context.Context, inv *TaxInvoice) error
	ScheduleRetry(ctx context.Context, inv *TaxInvoice) error
	Pause(ctx context.Context, inv *TaxInvoice) error
	// Defer postpones a PENDING credit note without incrementing attempts. It
	// is used while the sale invoice has not issued yet.
	Defer(ctx context.Context, inv *TaxInvoice, next time.Time, reason string) error
	ResetForRetry(ctx context.Context, inv *TaxInvoice) error
	OldestOpen(ctx context.Context) (time.Time, error)

	// SumActiveCreditNotesByOrder returns the gross credit already reserved or
	// issued for an order (PENDING, PAUSED, and ISSUED). It is used to stop a
	// second captured payment on the same order from producing a duplicate
	// full-order credit note.
	SumActiveCreditNotesByOrder(ctx context.Context, orderID ID) (int64, error)
}

// TaxBackfillRepository finds rows that predate Sprint 8. Both methods are
// bounded by a mandatory date window.
type TaxBackfillRepository interface {
	ListPaidOrdersMissingSale(ctx context.Context, from, to time.Time, limit int) ([]ID, error)
	ListSucceededRefundsMissingCreditNote(ctx context.Context, from, to time.Time, limit int) ([]ID, error)
}

type MailMessage struct {
	To      string
	Subject string
	Body    string
}

type Mailer interface {
	Send(ctx context.Context, msg MailMessage) error
}

type InitiateRequest struct {
	PaymentID     ID
	OrderID       ID
	AmountMinor   int64
	Currency      string
	Method        PaymentMethod
	CustomerPhone string
	Email         string
	Reference     string
	CallbackURL   string
	// Simulate is honoured only by the mock adapter. Real providers ignore it.
	// It lets the contract suite exercise provider failure modes without a
	// network or credentials.
	Simulate string
}

type NextAction struct {
	Type string // "redirect", "await_prompt", "none"
	URL  string // For redirect
}

type InitiateResult struct {
	PaymentID   ID
	Provider    string
	ProviderRef string
	NextAction  NextAction
}

type WebhookEvent struct {
	ProviderEventID string
	ProviderRef     string
	Status          PaymentStatus
	AmountMinor     int64
	Currency        string
	ProviderTxnID   string
	FailureReason   string
	RawPayload      []byte
	SignatureValid  bool
	// Ignored marks a verified event whose type we do not act on. The webhook
	// inbox still records it and the endpoint returns 200 so the provider
	// stops retrying.
	Ignored bool
}

type RefundRequest struct {
	PaymentID     ID
	AmountMinor   int64
	Currency      string
	ProviderRef   string
	ProviderTxnID string
	Reason        string
}

type RefundResult struct {
	ProviderRef string
	Status      string
}

type PaymentProvider interface {
	Name() string
	Initiate(ctx context.Context, req InitiateRequest) (InitiateResult, error)
	VerifyWebhook(ctx context.Context, rawBody []byte, headers map[string]string) (WebhookEvent, error)
	Status(ctx context.Context, providerRef string) (WebhookEvent, error)
	Refund(ctx context.Context, req RefundRequest) (RefundResult, error)
}

// PaymentProviderResolver selects a provider by payment method or by the
// provider name recorded on a payment/webhook. It is implemented by the
// adapter registry and keeps call sites free of provider-name branching.
type PaymentProviderResolver interface {
	ForMethod(method PaymentMethod) (PaymentProvider, error)
	ForWebhook(provider string) (PaymentProvider, error)
	ForName(provider string) (PaymentProvider, error)
}

type PaymentRepository interface {
	Create(ctx context.Context, p *Payment) error
	GetByID(ctx context.Context, id ID) (*Payment, error)
	GetByProviderRef(ctx context.Context, provider, ref string) (*Payment, error)
	GetLatestByOrderID(ctx context.Context, orderID ID) (*Payment, error)
	GetLatestSucceededByOrderID(ctx context.Context, orderID ID) (*Payment, error)
	ListByStatus(ctx context.Context, status PaymentStatus, limit int) ([]*Payment, error)
	ListByOrder(ctx context.Context, orderID ID) ([]*Payment, error)
	ListStaleOpen(ctx context.Context, before time.Time, limit int) ([]*Payment, error)
	UpdateStatus(ctx context.Context, p *Payment) error
}

type RefundCompletion struct {
	Refund      *Refund
	Payment     *Payment
	OrderID     ID
	OrderStatus Status
	History     []StatusChange
	Outbox      *OutboxEvent
}

type RefundRepository interface {
	// Reserve locks the payment row, verifies that the new refund fits within
	// the captured amount minus all active refunds, and inserts the refund in
	// PENDING state. It returns the captured amount and the total reserved
	// after this refund so the caller can detect a full refund.
	Reserve(ctx context.Context, r *Refund) (capturedMinor, reservedMinor int64, err error)
	GetByID(ctx context.Context, id ID) (*Refund, error)
	GetByIdempotencyKey(ctx context.Context, paymentID ID, key string) (*Refund, error)
	ListByOrder(ctx context.Context, orderID ID) ([]*Refund, error)
	ListByPayment(ctx context.Context, paymentID ID) ([]*Refund, error)
	SumActiveByPayment(ctx context.Context, paymentID ID) (int64, error)
	Complete(ctx context.Context, c RefundCompletion) error
	Fail(ctx context.Context, r *Refund, outbox *OutboxEvent) error
}

type ReconciliationRun struct {
	ID           ID
	Provider     string
	WindowStart  time.Time
	WindowEnd    time.Time
	MatchedCount int
	MissingCount int
	DriftMinor   int64
	Details      []byte
	CreatedAt    time.Time
}

type ReconciliationRepository interface {
	RecordRun(ctx context.Context, run *ReconciliationRun) error
	ListRuns(ctx context.Context, limit int) ([]*ReconciliationRun, error)
}

type WebhookRecord struct {
	ID              ID
	Provider        string
	ProviderEventID string
	SignatureValid  bool
	RawBody         []byte
	SourceIP        string
	ReceivedAt      time.Time
}

type WebhookRepository interface {
	IsProcessed(ctx context.Context, provider, eventID string) (bool, error)
	ProcessWebhookTx(ctx context.Context, webhook WebhookRecord, payment *Payment, order *Order, outbox *OutboxEvent) error
}
