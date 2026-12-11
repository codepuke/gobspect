package query_test

import (
	"bytes"
	"encoding/gob"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/codepuke/gobspect"
	"github.com/codepuke/gobspect/query"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every example in query/README.md, run against data of the shape the README
// describes. The subtests follow the README's sections in order.

type readmeAddress struct {
	Street string
	Zip    string
}

type readmeCustomer struct {
	Name    string
	Email   string
	Address readmeAddress
}

type readmeShipping struct{ Address readmeAddress }

type readmeItem struct {
	ID       int
	SKU      string
	Price    float64
	Count    int
	Address  readmeAddress
	Shipping readmeShipping
}

type readmeDiscount struct{ Percent int }

type readmeOrder struct {
	ID       int
	Customer readmeCustomer
	Items    []readmeItem
	PlacedAt time.Time
	Status   string
	Region   string
	Discount *readmeDiscount
	Formula  string
	Name     string
	Note     string
}

type readmeServer struct {
	Status string
	Tags   []string
}

type readmeLaptop struct {
	Status string
	Owner  string
}

type readmeNetworkDevice struct {
	Config struct {
		Status string
		Tags   []string
	}
}

type readmeStore struct {
	Orders    []readmeOrder
	Meta      map[string]string
	CreatedAt time.Time
}

var readmeTime = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

func readmeOrders() []readmeOrder {
	item := func(id int, sku string, price float64, count int) readmeItem {
		return readmeItem{
			ID: id, SKU: sku, Price: price, Count: count,
			Address:  readmeAddress{Street: "1 Main", Zip: "1000" + sku},
			Shipping: readmeShipping{Address: readmeAddress{Zip: "2000" + sku}},
		}
	}
	return []readmeOrder{
		{
			ID: 1, Customer: readmeCustomer{Name: "Ada", Email: "ada@x", Address: readmeAddress{Street: "Ada St"}},
			Items: []readmeItem{item(11, "A1", 9.5, 5)}, PlacedAt: readmeTime,
			Status: "active", Region: "us", Formula: "a<b", Name: `say "hi"`, Note: "x]y",
		},
		{
			ID: 2, Customer: readmeCustomer{Name: "Grace", Email: "grace@x"},
			Items: []readmeItem{item(21, "B1", 150, 1), item(22, "B2", 0.5, 5)}, PlacedAt: readmeTime,
			Status: "err_timeout", Region: "eu", Discount: &readmeDiscount{Percent: 10},
		},
		{
			ID: 3, Customer: readmeCustomer{Address: readmeAddress{Street: "Nameless Rd"}},
			Items: []readmeItem{item(31, "C1", 20, 2)}, PlacedAt: readmeTime,
			Status: "shipped", Region: "us", Formula: "a>b", Name: "done!",
		},
	}
}

// strs returns the strings among vs.
func strs(vs []gobspect.Value) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		if s, ok := v.(gobspect.StringValue); ok {
			out = append(out, s.V)
		}
	}
	return out
}

// fieldNames returns the field names of a struct value.
func fieldNames(v gobspect.Value) []string {
	var out []string
	for _, f := range v.(gobspect.StructValue).Fields {
		out = append(out, f.Name)
	}
	return out
}

// ids returns the ID field of each result.
func ids(t *testing.T, vs []gobspect.Value) []int64 {
	t.Helper()
	out := make([]int64, len(vs))
	for i, v := range vs {
		out[i] = query.MustGet(v, "ID").(gobspect.IntValue).V
	}
	return out
}

func TestReadmeQuickStart(t *testing.T) {
	store := decodeOne(t, readmeStore{
		Orders:    readmeOrders(),
		Meta:      map[string]string{"env": "prod", "region": "eu", "version": "3"},
		CreatedAt: readmeTime,
	})
	slice := decodeOne(t, readmeOrders())

	name, ok := query.Get(store, "Orders.0.Customer.Name")
	require.True(t, ok)
	assert.Equal(t, gobspect.StringValue{V: "Ada"}, name)
	assert.Equal(t, []string{"Ada", "Grace"}, strs(query.All(store, "Orders.*.Customer.Name")))

	// Struct root and slice root.
	assert.Equal(t, []int64{1}, ids(t, query.All(store, "Orders[Status=active]")))
	assert.Equal(t, []int64{1}, ids(t, query.All(slice, "[Status=active]")))
	assert.Equal(t, []string{"Ada", "Grace"}, strs(query.All(slice, "*.Customer.Name")))
	assert.Equal(t, query.All(store, "Orders[Status=active].Items.*"), query.All(slice, "[Status=active].Items.*"))

	keys, ok := query.Keys(store, "Orders.0")
	require.True(t, ok)
	assert.Equal(t, []string{"ID", "Customer", "Items", "PlacedAt", "Status", "Region", "Formula", "Name", "Note"}, keys,
		"the README's order has only the first four fields set")
	plain := decodeOne(t, readmeStore{Orders: []readmeOrder{{ID: 1, Customer: readmeCustomer{Name: "Ada"}, Items: []readmeItem{{ID: 1}}, PlacedAt: readmeTime}}})
	keys, _ = query.Keys(plain, "Orders.0")
	assert.Equal(t, []string{"ID", "Customer", "Items", "PlacedAt"}, keys)

	assert.Equal(t, gobspect.StringValue{V: "Ada"}, query.MustGet(store, "Orders.0.Customer.Name"))
}

func TestReadmePathSyntax(t *testing.T) {
	root := decodeOne(t, map[string]any{"user-id": "u1", "a/b": "slash", "日本": "jp"})
	for key, want := range map[string]string{"user-id": "u1", "a/b": "slash", "日本": "jp"} {
		got, ok := query.Get(root, key)
		require.True(t, ok, key)
		assert.Equal(t, gobspect.StringValue{V: want}, got)
	}
	v, ok := query.Get(root, "")
	require.True(t, ok)
	assert.Equal(t, root, v)
}

func TestReadmeFilters(t *testing.T) {
	structs := decodeOne(t, readmeStore{Orders: readmeOrders()})

	t.Run("where a filter applies", func(t *testing.T) {
		gob.Register(map[string]any{})
		maps := decodeOne(t, map[string][]map[string]any{"Orders": {
			{"ID": 1, "Status": "active"}, {"ID": 2, "Status": "err_timeout"}, {"ID": 3, "Status": "shipped"},
		}})
		for _, root := range []gobspect.Value{structs, maps} {
			assert.Equal(t, []int64{1}, ids(t, query.All(root, "Orders[Status=active]")))
			assert.Equal(t, []int64{3}, ids(t, query.All(root, "Orders.*[Status=shipped]")))
		}

		order := query.MustGet(structs, "Orders.2")
		assert.Equal(t, []gobspect.Value{order}, query.All(order, "[Status=shipped]"), "a struct is kept as a whole")
		assert.Empty(t, query.All(order, "[Status=active]"))

		byID := decodeOne(t, map[string]map[string]readmeOrder{"Orders": {"a": readmeOrders()[0], "c": readmeOrders()[2]}})
		assert.Equal(t, []int64{1}, ids(t, query.All(byID, "Orders[Status=active]")))
		assert.Equal(t, []int64{1}, ids(t, query.All(byID, "Orders.*[Status=active]")))
	})

	t.Run("combining filters", func(t *testing.T) {
		delivered := readmeOrders()
		delivered[1].Status = "delivered"
		root := decodeOne(t, readmeStore{Orders: delivered})
		assert.Equal(t, []int64{2, 3}, ids(t, query.All(root, "Orders[Status=shipped]|[Status=delivered]")))
		assert.Equal(t, []int64{3}, ids(t, query.All(root, "Orders[Region=us][Status=shipped]|[Status=delivered]")))
		assert.Equal(t, query.All(root, "Orders[Region=us][Status=active]"), query.All(root, "Orders[Status=active][Region=us]"))
	})

	t.Run("quoting patterns", func(t *testing.T) {
		assert.Equal(t, []int64{1}, ids(t, query.All(structs, `Orders[Formula="a<b"]`)))
		assert.Equal(t, []int64{3}, ids(t, query.All(structs, `Orders[Name="done!"]`)))
		assert.Equal(t, []int64{1}, ids(t, query.All(structs, `Orders[Name="say \"hi\""]`)))
		assert.Equal(t, []int64{1}, ids(t, query.All(structs, `Orders[Note="x]y"]`)))
		// The README's [Status="done!"] example, on a Status of "done!".
		done := readmeOrders()
		done[0].Status = "done!"
		assert.Equal(t, []int64{1}, ids(t, query.All(decodeOne(t, readmeStore{Orders: done}), `Orders[Status="done!"]`)))
	})

	t.Run("existence filter", func(t *testing.T) {
		assert.Equal(t, []int64{1, 2, 3}, ids(t, query.All(structs, "Orders[Customer!]")))
		items := query.All(structs, "Orders[Discount!].Items")
		require.Len(t, items, 1)
		assert.Len(t, items[0].(gobspect.SliceValue).Elems, 2)
		assert.Equal(t, []int64{1, 3}, ids(t, query.All(structs, "Orders[Discount!!]")))
	})

	t.Run("glob filter", func(t *testing.T) {
		tests := []struct {
			pattern string
			match   []string
			miss    []string
		}{
			{"active", []string{"active"}, []string{"inactive", "active2"}},
			{"err*", []string{"err", "error"}, []string{"an error"}},
			{"*_v2", []string{"api_v2", "_v2"}, []string{"api_v3"}},
			{"*foo*", []string{"foo", "a foo b"}, []string{"fo"}},
			{"*", []string{"", "anything/at/all"}, nil},
			{"?*", []string{"x", "xyz"}, []string{""}},
			{"ERR_?", []string{"ERR_1", "ERR_é"}, []string{"ERR_", "ERR_12"}},
			{"https://*", []string{"https://x/y/z"}, []string{"http://x"}},
			{`"v[0-9]*"`, []string{"v1", "v2.0"}, []string{"vx", "v"}},
			{`"v[^0-9]*"`, []string{"vx"}, []string{"v1"}},
			{`"\*"`, []string{"*"}, []string{"x", "**"}},
		}
		for _, tt := range tests {
			t.Run(tt.pattern, func(t *testing.T) {
				for _, s := range tt.match {
					assert.Len(t, query.All(rec("S", str(s)), "[S="+tt.pattern+"]"), 1, "%q should match", s)
				}
				for _, s := range tt.miss {
					assert.Empty(t, query.All(rec("S", str(s)), "[S="+tt.pattern+"]"), "%q should not match", s)
				}
			})
		}

		for _, bad := range []string{`[S="[a-"]`, `[S="[]"]`, `[S="[z-a]"]`, `[S=\]`, `[S=[0-9]x]`} {
			_, err := query.Parse(bad)
			assert.Error(t, err, bad)
		}

		// Globs test strings only, in both polarities.
		typed := decodeOne(t, struct {
			N  int
			At time.Time
		}{N: 5, At: readmeTime})
		for _, expr := range []string{"[N=*]", "[N!=x]", "[At=*]", "[At!=x]", "[Missing=*]", "[Missing!=x]"} {
			assert.Empty(t, query.All(typed, expr), expr)
		}

		assert.Equal(t, []int64{1}, ids(t, query.All(structs, "Orders[Status=active]")))
		assert.Equal(t, []int64{2}, ids(t, query.All(structs, "Orders[Status=err*]")))
		assert.Equal(t, []string{"Ada", "Grace"}, strs(query.All(structs, "Orders[Status=?*].Customer.Name")))
		assert.Len(t, query.All(structs, "Orders[Status=?*].Customer"), 3)
	})

	t.Run("contains filter", func(t *testing.T) {
		type Resource struct {
			Name string
			Tags []string
		}
		root := decodeOne(t, struct{ Resources []Resource }{[]Resource{
			{"r1", []string{"devops", "prod-eu"}},
			{"r2", []string{"", "staging"}},
			{"r3", nil},
			{"r4", []string{"payments-svc", "infra-core", "ERR_7"}},
		}})
		names := func(expr string) []string { return strs(query.All(root, expr+".Name")) }

		assert.Equal(t, []string{"r1"}, names("Resources[Tags~devops]"))
		assert.Equal(t, []string{"r1"}, names("Resources[Tags~prod*]"))
		assert.Equal(t, []string{"r4"}, names("Resources[Tags~*svc]"))
		assert.Equal(t, []string{"r4"}, names("Resources[Tags~*infra*]"))
		assert.Equal(t, []string{"r1", "r2", "r4"}, names("Resources[Tags~*]"))
		assert.Equal(t, []string{"r1", "r2", "r4"}, names("Resources[Tags~?*]"))
		assert.Equal(t, []string{"r4"}, names("Resources[Tags~ERR_?]"))
		assert.Equal(t, []string{"r2", "r4"}, names("Resources[Tags!~devops]"), "absent Tags fail both forms")
	})

	t.Run("numeric and bool comparison", func(t *testing.T) {
		type Flag struct {
			ID      int
			Enabled bool
		}
		items := query.All(structs, "Orders.*.Items[Count==5].SKU")
		assert.Equal(t, []string{"A1", "B2"}, strs(items))
		assert.Equal(t, []string{"A1", "B2", "C1"}, strs(query.All(structs, "Orders.*.Items[Price<100].SKU")))
		assert.Equal(t, []string{"A1", "B1", "B2", "C1"}, strs(query.All(structs, "Orders.*.Items[Price>=0].SKU")))

		flags := decodeOne(t, struct{ Flags []Flag }{[]Flag{{1, true}, {2, false}}})
		assert.Equal(t, []int64{1}, ids(t, query.All(flags, "Flags[Enabled==true]")))
		assert.Equal(t, []int64{1}, ids(t, query.All(flags, "Flags[Enabled==TRUE]")))
		assert.Equal(t, []int64{1}, ids(t, query.All(flags, "Flags[Enabled==True]")))
		// gob omits a false struct field, so ==false finds nothing on a
		// struct record; [Enabled!!] does. Map records keep false entries.
		assert.Empty(t, query.All(flags, "Flags[Enabled==false]"))
		assert.Equal(t, []int64{2}, ids(t, query.All(flags, "Flags[Enabled!!]")))
		mapFlags := decodeOne(t, map[string][]map[string]bool{"Flags": {{"Enabled": true}, {"Enabled": false}}})
		assert.Len(t, query.All(mapFlags, "Flags[Enabled==false]"), 1)
		type counted struct{ ID, Count int }
		counts := decodeOne(t, []counted{{1, 0}, {2, 3}})
		assert.Empty(t, query.All(counts, "[Count==0]"))
		assert.Equal(t, []int64{1}, ids(t, query.All(counts, "[Count!!]")))
		assert.Empty(t, query.All(flags, "Flags[Enabled<1]"), "ordering never matches a bool field")

		for _, bad := range []string{"[Enabled==banana]", "[Enabled<true]"} {
			_, err := query.Parse(bad)
			pe, ok := errors.AsType[*query.ParseError](err)
			require.True(t, ok, bad)
			assert.NotEmpty(t, pe.Msg)
			assert.Panics(t, func() { query.All(flags, bad) })
		}

		ints := list(
			gobspect.UintValue{V: 18446744073709551615},
			gobspect.UintValue{V: 18446744073709551614},
			gobspect.IntValue{V: 1 << 53},
			gobspect.IntValue{V: 1<<53 + 1},
			gobspect.FloatValue{V: 2.5},
		)
		records := list()
		for _, v := range ints.Elems {
			records.Elems = append(records.Elems, rec("N", v))
		}
		count := func(expr string) int { return len(query.All(records, expr)) }
		assert.Equal(t, 1, count("[N==18446744073709551615]"))
		assert.Equal(t, 1, count("[N==9007199254740993]"))
		assert.Equal(t, 5, count("[N<99999999999999999999]"))
		assert.Equal(t, 1, count("[N==9007199254740992.0]"), "the integer is never rounded")
		assert.Equal(t, 1, count("[N>+18446744073709551614]"))
		assert.Equal(t, 5, count("[N<1e400]"))
		assert.Equal(t, 1, count("[N==+2.5]"))
		assert.Equal(t, 1, count("[N==0x1.4p1]"))
		assert.Equal(t, 3, count("[N>-Inf][N<1e16]"))
		for _, op := range []string{"==", "<", ">", "<=", ">="} {
			assert.Zero(t, count("[N"+op+"NaN]"), op)
		}
		nan := list(rec("N", gobspect.FloatValue{V: math.NaN()}))
		assert.Empty(t, query.All(nan, "[N<1]"))
		assert.Empty(t, query.All(nan, "[N>=1]"))
	})
}

func TestReadmeRecursiveDescent(t *testing.T) {
	type Product struct {
		Name  string
		Price float64
	}
	type Shelf struct {
		Products []Product
		Featured Product
	}
	catalog := decodeOne(t, struct{ Shelves []Shelf }{[]Shelf{
		{Products: []Product{{"a", 1}, {"b", 2}}, Featured: Product{"c", 3}},
	}})
	assert.Equal(t, []gobspect.Value{gobspect.FloatValue{V: 1}, gobspect.FloatValue{V: 2}, gobspect.FloatValue{V: 3}},
		query.All(catalog, "..Price"))
	first, ok := query.Get(catalog, "..Price")
	require.True(t, ok)
	assert.Equal(t, gobspect.FloatValue{V: 1}, first)

	type Account struct {
		Orders []struct{ Name string }
		Sub    *Account
	}
	nested := decodeOne(t, Account{
		Orders: []struct{ Name string }{{"o1"}},
		Sub:    &Account{Orders: []struct{ Name string }{{"o2"}, {"o3"}}},
	})
	assert.Equal(t, []string{"o1", "o2", "o3"}, strs(query.All(nested, "..Orders.*.Name")))
	assert.Equal(t, []string{"o1", "o2", "o3"}, strs(query.All(nested, "..Orders..Name")))

	_, err := query.Parse("..SKU,Price")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'..[SKU!].SKU,...'")
	items := decodeOne(t, readmeStore{Orders: readmeOrders()})
	assert.Len(t, query.All(items, "..[SKU!].SKU,Price"), 4)

	gob.Register(readmeServer{})
	gob.Register(readmeLaptop{})
	gob.Register(readmeNetworkDevice{})
	nd := readmeNetworkDevice{}
	nd.Config.Status, nd.Config.Tags = "active", []string{"devops"}
	inventory := decodeOne(t, struct{ Resources []any }{[]any{
		readmeServer{Status: "active", Tags: []string{"devops"}},
		readmeLaptop{Status: "active", Owner: "ann"},
		readmeServer{Status: "retired", Tags: []string{"devops"}},
		nd,
	}})
	assert.Len(t, query.All(inventory, "Resources.*..[Status=active]"), 3)
	assert.Len(t, query.All(inventory, "Resources.*..[Tags~devops][Status=active]"), 2)
}

func TestReadmeProjection(t *testing.T) {
	root := decodeOne(t, readmeStore{Orders: readmeOrders()})
	items := query.MustGet(root, "Orders.1")

	rows := query.All(items, "Items.*.SKU,Price")
	require.Len(t, rows, 2)
	assert.Equal(t, gobspect.ProjectionTypeName, rows[0].(gobspect.StructValue).TypeName)
	assert.Equal(t, []string{"SKU", "Price"}, fieldNames(rows[0]))
	assert.Equal(t, rows, query.All(items, "Items.*.SKU , Price"), "whitespace around commas is ignored")

	contact := query.MustGet(root, "Orders.0.Customer.Name,Email")
	assert.Equal(t, []string{"Name", "Email"}, fieldNames(contact))
	assert.Equal(t, gobspect.StringValue{V: "ada@x"}, query.MustGet(contact, "Email"))

	missing := query.MustGet(root, "Orders.2.Customer.Name,Email")
	assert.Equal(t, gobspect.NilValue{}, query.MustGet(missing, "Name"))

	nestedRow := query.All(items, "Items.*.SKU,Price,Address/Zip")[0].(gobspect.StructValue)
	assert.Equal(t, "Zip", nestedRow.Fields[2].Name)
	assert.Equal(t, gobspect.StringValue{V: "1000B1"}, nestedRow.Fields[2].Value)

	deep := query.All(items, "Items.*.ID,Shipping/Address/Zip")[1].(gobspect.StructValue)
	assert.Equal(t, []string{"ID", "Zip"}, []string{deep.Fields[0].Name, deep.Fields[1].Name})
	assert.Equal(t, gobspect.StringValue{V: "2000B2"}, deep.Fields[1].Value)

	type Holder struct{ Meta any }
	gob.Register(readmeShipping{})
	held := decodeOne(t, Holder{Meta: readmeShipping{Address: readmeAddress{Zip: "z"}}})
	assert.Equal(t, gobspect.StringValue{V: "z"}, query.MustGet(held, "Meta,Meta/Address/Zip").(gobspect.StructValue).Fields[1].Value)

	slashKey := decodeOne(t, map[string]string{"Address/Zip": "literal"})
	assert.Equal(t, gobspect.StringValue{V: "literal"}, query.MustGet(slashKey, "Address/Zip"))

	msg := panicMessage(func() { query.All(root, "Billing/Zip,Shipping/Zip") })
	assert.Contains(t, msg, `duplicate projection column "Zip": "Billing/Zip" and "Shipping/Zip" both end in it`)
}

func TestReadmeMapKeys(t *testing.T) {
	root := decodeOne(t, struct {
		AddressBook map[string]readmeAddress
		ByZip       map[string]string
		Offsets     map[string]int
		OrdersByID  map[int]readmeOrder
	}{
		AddressBook: map[string]readmeAddress{"home": {Street: "Home St"}, "42": {Street: "Answer Ave"}},
		ByZip:       map[string]string{"02134": "Allston", "2134": "nowhere"},
		Offsets:     map[string]int{"-1": -100, "0": 0, "1": 100},
		OrdersByID:  map[int]readmeOrder{7: {ID: 7, Status: "active"}, 8: {ID: 8, Status: "shipped"}},
	})

	assert.Equal(t, gobspect.StringValue{V: "Home St"}, query.MustGet(root, "AddressBook.home.Street"))
	assert.Equal(t, gobspect.StringValue{V: "Answer Ave"}, query.MustGet(root, "AddressBook.42.Street"))
	assert.Equal(t, gobspect.StringValue{V: "Allston"}, query.MustGet(root, "ByZip.02134"))
	assert.Equal(t, gobspect.IntValue{V: -100}, query.MustGet(root, "Offsets.-1"))
	_, ok := query.Get(root, "OrdersByID.7")
	assert.False(t, ok, "map[int]T is not navigable by index")
	assert.Equal(t, []int64{7}, ids(t, query.All(root, "OrdersByID.*[Status=active]")))
}

func TestReadmeAPIReference(t *testing.T) {
	root := decodeOne(t, readmeStore{
		Orders:    readmeOrders(),
		Meta:      map[string]string{"env": "prod", "region": "eu", "version": "3"},
		CreatedAt: readmeTime,
	})

	msg := panicMessage(func() { query.MustGet(root, "Orders.*.Discount.Code") })
	assert.Equal(t, `query.MustGet: path "Orders.*.Discount.Code" did not resolve at segment "Code"`, msg)
	assert.Panics(t, func() { query.MustAll(root, "Orders.*.Discount.Code") })
	assert.Panics(t, func() { query.Get(root, "Orders[") })
	assert.Nil(t, query.All(root, "Missing"))

	p, err := query.Parse("Orders.*.Customer[Name=?*].Address")
	require.NoError(t, err)
	addrs := query.AllPath(root, p)
	require.Len(t, addrs, 2, "Ada and Grace have names; gob always encodes struct fields")
	assert.Equal(t, gobspect.StringValue{V: "Ada St"}, query.MustGet(addrs[0], "Street"))

	_, err = query.Parse("Orders[Status")
	require.Error(t, err)
	assert.Equal(t, `at position 6 in "Orders[Status": unclosed '['`, err.Error())

	for _, expr := range []string{"Orders.*[Status=shipped][Region=us]", "Zips.02134", `[Note="x]y"]`} {
		p, err := query.Parse(expr)
		require.NoError(t, err)
		again, err := query.Parse(p.String())
		require.NoError(t, err)
		assert.Equal(t, p, again)
	}

	var seen int
	for range query.AllPathSeq(root, p) {
		seen++
		break
	}
	assert.Equal(t, 1, seen)
	assert.Equal(t, query.All(root, "Orders.*.ID"), slices.Collect(query.AllSeq(root, "Orders.*.ID")))

	keys, ok := query.Keys(root, "")
	require.True(t, ok)
	assert.Equal(t, []string{"Orders", "Meta", "CreatedAt"}, keys)
	keys, _ = query.Keys(root, "Orders")
	assert.Equal(t, []string{"0", "1", "2"}, keys)
	keys, _ = query.Keys(root, "Meta")
	assert.ElementsMatch(t, []string{"env", "region", "version"}, keys)
	_, ok = query.Keys(root, "Orders.0.ID")
	assert.False(t, ok)
	_, ok = query.Keys(root, "CreatedAt")
	assert.False(t, ok)
}

func TestReadmeSchemaAt(t *testing.T) {
	type LineItem struct {
		SKU   string
		Price float64
	}
	type Order struct {
		Items []LineItem
		ByKey map[string]LineItem
	}
	var buf bytes.Buffer
	require.NoError(t, gob.NewEncoder(&buf).Encode(Order{
		Items: []LineItem{{"a", 1}},
		ByKey: map[string]LineItem{"k": {"b", 2}},
	}))
	schema, err := gobspect.New().Stream(&buf).Schema()
	require.NoError(t, err)

	at := func(expr string) (string, error) {
		p, err := query.Parse(expr)
		require.NoError(t, err)
		return query.SchemaAt(schema, "Order", p)
	}
	for expr, want := range map[string]string{
		"Items.*.Price":                   "float",
		"..Price":                         "LineItem|float",
		"ByKey.k":                         "LineItem",
		"Items":                           "[]LineItem",
		"..[SKU!]":                        "LineItem|map[string]LineItem",
		"Items.*.SKU,Price":               "struct { SKU string; Price float }",
		"Items.*.SKU,Price.Price":         "float",
		"ByKey.*.Price,Nope":              "struct { Price float; Nope nil }",
		"Items[Price>1]":                  "LineItem",
		"Items[SKU!!]":                    "LineItem",
		"..[Nope!!]":                      "LineItem|Order|[]LineItem|float|map[string]LineItem|string",
		"ByKey[SKU=a].Price":              "float",
		"Items.*[SKU=a]|[Price==1].Price": "float",
	} {
		got, err := at(expr)
		require.NoError(t, err, expr)
		assert.Equal(t, want, got, expr)
	}
	for _, expr := range []string{"Items.Price", "Items[Nope!]", "Items.0.SKU.X", "Items.0.SKU,Price.Nope"} {
		_, err := at(expr)
		assert.Error(t, err, expr)
	}
	got, err := at("..Nope")
	require.NoError(t, err)
	assert.Equal(t, "LineItem", got, "a ByKey entry could be keyed Nope")
}
