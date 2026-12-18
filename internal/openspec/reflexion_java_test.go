package openspec

import (
	"slices"
	"testing"
	"testing/fstest"
)

func javaMultiModuleFixture() fstest.MapFS {
	return fstest.MapFS{
		"orders-common/src/main/java/com/acme/orders/OrderId.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
public record OrderId(String value) {}
`)},
		"orders-common/src/main/java/com/acme/orders/OrderStatus.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
public enum OrderStatus { NEW, PAID }
`)},
		"orders-common/src/main/java/com/acme/orders/OrderRules.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
public class OrderRules {
    public static boolean isValid(OrderId id) { return id != null; }
}
`)},
		"orders-common/src/main/java/com/acme/shared/Money.java": &fstest.MapFile{Data: []byte(`package com.acme.shared;
public record Money(long cents) {}
`)},
		"orders-common/src/main/java/com/acme/shared/Tax.java": &fstest.MapFile{Data: []byte(`package com.acme.shared;
public interface Tax {}
`)},
		"other-service/src/main/java/com/acme/shared/OtherHelper.java": &fstest.MapFile{Data: []byte(`package com.acme.shared;
public class OtherHelper {}
`)},
		"orders-service/src/main/java/com/acme/orders/OrderService.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;

import java.util.List;
import java.util.*;
import static java.util.Objects.requireNonNull;
import org.springframework.stereotype.Service;

@Service
public class OrderService {
    public OrderStatus confirm(OrderId id) {
        requireNonNull(id);
        return OrderStatus.PAID;
    }
}
`)},
		"billing-service/src/main/java/com/acme/billing/BillingService.java": &fstest.MapFile{Data: []byte(`package com.acme.billing;

import com.acme.shared.*;
import static com.acme.orders.OrderRules.isValid;

public class BillingService {
    private Tax tax;
    public boolean charge(Money m) { return isValid(null) && m != null && tax != null; }
}
`)},
		"wildcard-static/src/main/java/com/acme/ws/Helper.java": &fstest.MapFile{Data: []byte(`package com.acme.ws;

import static com.acme.orders.OrderRules.*;

public class Helper {
    public boolean ok() { return isValid(null); }
}
`)},
		"rogue-service/src/main/java/com/acme/rogue/Rogue.java": &fstest.MapFile{Data: []byte(`package com.acme.rogue;
import com.acme.billing.BillingService;
public class Rogue { BillingService b; }
`)},
		"orders-common/src/test/java/com/acme/orders/OrderIdTest.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
import com.acme.billing.BillingService;
class OrderIdTest { BillingService b; }
`)},
		"orders-common/src/integrationTest/java/com/acme/orders/OrderIT.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
import com.acme.billing.BillingService;
class OrderIT { BillingService b; }
`)},
		"orders-common/build/generated/Gen.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
import com.acme.billing.BillingService;
class Gen { BillingService b; }
`)},
		"orders-common/target/classes/Gen2.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
import com.acme.billing.BillingService;
class Gen2 { BillingService b; }
`)},
	}
}

func TestCheckReflexionJavaTwoPassImportsAndMultiModule(t *testing.T) {
	fsys := javaMultiModuleFixture()

	arch := Architecture{
		Components: []Component{
			{ID: "orders-common", Name: "Orders Common", Code: []string{"orders-common"}},
			{ID: "orders-service", Name: "Orders Service", Code: []string{"orders-service"}},
			{ID: "billing-service", Name: "Billing Service", Code: []string{"billing-service"}},
			{ID: "wildcard-static", Name: "Wildcard Static", Code: []string{"wildcard-static"}},
			{ID: "other-service", Name: "Other Service", Code: []string{"other-service"}},
			{ID: "rogue-service", Name: "Rogue Service", Code: []string{"rogue-service"}},
		},
		Relations: []Relation{
			{From: "orders-service", To: "orders-common", Via: "import", Label: "Same-package domain types"},
			{From: "billing-service", To: "orders-common", Via: "import", Label: "Static and wildcard imports"},
			{From: "wildcard-static", To: "orders-common", Via: "import", Label: "Wildcard static import"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to rogue->billing divergence, got %+v", report)
	}
	wantConv := []string{
		"billing-service->orders-common",
		"orders-service->orders-common",
		"wildcard-static->orders-common",
	}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	for _, conv := range report.Convergences {
		if !slices.Equal(conv.Signals, []string{"java_import"}) {
			t.Fatalf("expected java_import on %s->%s, got %+v", conv.From, conv.To, conv)
		}
	}
	if got := edgeIDs(report.Divergences); !slices.Equal(got, []string{"rogue-service->billing-service"}) {
		t.Fatalf("divergences = %v, want [rogue-service->billing-service]", got)
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected 0 absences, got %+v", report.Absences)
	}
}

func javaSpringKafkaFixture() fstest.MapFS {
	return fstest.MapFS{
		"orders-api/src/main/java/com/acme/orders/Topics.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;
public final class Topics {
    public static final String ORDER_CREATED = "orders.created";
}
`)},
		"orders-api/src/main/java/com/acme/orders/OrderController.java": &fstest.MapFile{Data: []byte(`package com.acme.orders;

import org.apache.kafka.clients.producer.ProducerRecord;
import org.springframework.kafka.core.KafkaTemplate;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/orders")
public class OrderController {
    private KafkaTemplate<String, String> kafkaTemplate;

    @GetMapping("/{id}")
    public String get(String id) { return id; }

    @PostMapping
    public void create(String payload) {
        kafkaTemplate.send(Topics.ORDER_CREATED, payload);
        new ProducerRecord<>("payments.requested", payload);
    }

    @DeleteMapping(path = "/{id}/cancel")
    public void cancel(String id) {}
}
`)},
		"payments-api/src/main/java/com/acme/payments/PaymentController.java": &fstest.MapFile{Data: []byte(`package com.acme.payments;

import org.springframework.kafka.annotation.KafkaListener;
import org.springframework.stereotype.Controller;
import org.springframework.web.bind.annotation.*;

@Controller
@RequestMapping(value = "/v1/payments")
public class PaymentController {
    @PutMapping("/{paymentId}")
    public void capture(String paymentId) {}

    @KafkaListener(topics = {"payments.requested", "payments.refunded"})
    public void onPaymentEvent(String msg) {}
}
`)},
		"notifications/src/main/java/com/acme/notify/OrderListener.java": &fstest.MapFile{Data: []byte(`package com.acme.notify;

import org.springframework.kafka.annotation.KafkaListener;

public class OrderListener {
    @KafkaListener(topics = "orders.created")
    public void onOrderCreated(String msg) {}
}
`)},
		"gateway/src/main/java/com/acme/gateway/OrdersFeign.java": &fstest.MapFile{Data: []byte(`package com.acme.gateway;

import org.springframework.cloud.openfeign.FeignClient;
import org.springframework.web.bind.annotation.GetMapping;

@FeignClient(name = "orders", path = "/api/orders")
public interface OrdersFeign {
    @GetMapping("/{id}")
    String fetch(String id);
}
`)},
		"checkout/src/main/java/com/acme/checkout/CheckoutClient.java": &fstest.MapFile{Data: []byte(`package com.acme.checkout;

import org.springframework.web.client.RestClient;
import org.springframework.web.client.RestTemplate;
import org.springframework.web.reactive.function.client.WebClient;

public class CheckoutClient {
    private RestClient restClient;
    private RestTemplate restTemplate;
    private WebClient webClient;

    public void run(String id) {
        restClient.put().baseUrl("http://payments/v1/payments").uri("/{id}", id);
        restTemplate.postForObject("http://orders/api/orders", "{}", String.class);
        webClient.delete().uri("/api/orders/{id}/cancel", id);
    }
}
`)},
		"rogue/src/main/java/com/acme/rogue/RogueSender.java": &fstest.MapFile{Data: []byte(`package com.acme.rogue;
import org.springframework.kafka.core.KafkaTemplate;
public class RogueSender {
    private KafkaTemplate<String, String> kafkaTemplate;
    public void fire() { kafkaTemplate.send("orders.created", "x"); }
}
`)},
	}
}

func TestCheckReflexionJavaSpringHTTPAndKafka(t *testing.T) {
	fsys := javaSpringKafkaFixture()

	arch := Architecture{
		Components: []Component{
			{ID: "orders-api", Name: "Orders API", Code: []string{"orders-api"}},
			{ID: "payments-api", Name: "Payments API", Code: []string{"payments-api"}},
			{ID: "notifications", Name: "Notifications", Code: []string{"notifications"}},
			{ID: "gateway", Name: "Gateway", Code: []string{"gateway"}},
			{ID: "checkout", Name: "Checkout", Code: []string{"checkout"}},
			{ID: "rogue", Name: "Rogue", Code: []string{"rogue"}},
		},
		Relations: []Relation{
			{From: "gateway", To: "orders-api", Via: "http", Label: "Feign HTTP"},
			{From: "checkout", To: "orders-api", Via: "http", Label: "RestTemplate and WebClient"},
			{From: "checkout", To: "payments-api", Via: "http", Label: "RestClient baseUrl+uri"},
			{From: "orders-api", To: "notifications", Via: "messaging", Label: "Order created Kafka topic"},
			{From: "orders-api", To: "payments-api", Via: "messaging", Label: "Payment requested Kafka topic"},
			{From: "checkout", To: "notifications", Via: "messaging", Label: "Declared unused Kafka link"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to undeclared rogue->notifications Kafka send, got %+v", report)
	}
	wantConv := []string{
		"checkout->orders-api",
		"checkout->payments-api",
		"gateway->orders-api",
		"orders-api->notifications",
		"orders-api->payments-api",
	}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	if msgEdge, ok := findReflexionEdge(report.Convergences, "orders-api", "notifications"); !ok || !slices.Equal(msgEdge.Signals, []string{"messaging"}) {
		t.Fatalf("expected messaging signal on orders-api->notifications, got %+v", msgEdge)
	}
	if div, ok := findReflexionEdge(report.Divergences, "rogue", "notifications"); !ok || !slices.Equal(div.Signals, []string{"messaging"}) {
		t.Fatalf("expected rogue->notifications [messaging] divergence, got %+v", report.Divergences)
	}
	if got := edgeIDs(report.Absences); !slices.Equal(got, []string{"checkout->notifications"}) {
		t.Fatalf("absences = %v, want [checkout->notifications]", got)
	}
}

func TestCheckReflexionSwiftBridgeAndHTTP(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod": &fstest.MapFile{Data: []byte("module example.com/swiftdemo\n\ngo 1.26\n")},
		"internal/desk/http.go": &fstest.MapFile{Data: []byte(`package desk
import (
	"net/http"
	"github.com/go-chi/chi/v5"
)
func Routes(r chi.Router, h http.HandlerFunc) {
	r.Get("/api/state", h)
}
`)},
		"macos/Sources/CoreKit/Model.swift": &fstest.MapFile{Data: []byte(`import Foundation
public struct DeskState { public init() {} }
`)},
		"macos/Sources/AppShell/App.swift": &fstest.MapFile{Data: []byte(`import AppKit
import Foundation
import WebKit
import CoreKit
// import ForbiddenKit

final class Shell {
    func connect(baseURL: String, webView: WKWebView, ucc: WKUserContentController) {
        let _ = URL(string: "\(baseURL)/api/state")
        // let _ = URL(string: "\(baseURL)/api/secret")
        ucc.add(self, name: "vernierNotifyDismiss")
        webView.evaluateJavaScript("window.__vernierNativeCommand && window.__vernierNativeCommand('reload')")
    }
}
`)},
		"macos/Sources/ForbiddenKit/Forbidden.swift": &fstest.MapFile{Data: []byte(`public struct Secret {}
`)},
		"web/src/app/bridge.ts": &fstest.MapFile{Data: []byte(`export function installBridge() {
  window.__vernierNativeCommand = (cmd: string) => console.log(cmd);
  window.webkit?.messageHandlers?.vernierNotifyDismiss?.postMessage("n1");
}
`)},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "desk", Name: "Desk", Code: []string{"internal/desk"}},
			{ID: "core-kit", Name: "CoreKit", Code: []string{"macos/Sources/CoreKit"}},
			{ID: "app-shell", Name: "AppShell", Code: []string{"macos/Sources/AppShell"}},
			{ID: "forbidden-kit", Name: "ForbiddenKit", Code: []string{"macos/Sources/ForbiddenKit"}},
			{ID: "ui-desk", Name: "UI Desk", Code: []string{"web/src/app"}},
		},
		Relations: []Relation{
			{From: "app-shell", To: "core-kit", Via: "import", Label: "Swift local module import"},
			{From: "app-shell", To: "desk", Via: "http", Label: "Swift calls /api/state"},
			{From: "app-shell", To: "ui-desk", Via: "bridge", Label: "WKWebView bridge"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true, got divergences=%+v", report.Divergences)
	}
	wantConv := []string{"app-shell->core-kit", "app-shell->desk", "app-shell->ui-desk"}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	if e, ok := findReflexionEdge(report.Convergences, "app-shell", "core-kit"); !ok || !slices.Equal(e.Signals, []string{"swift_import"}) {
		t.Fatalf("unexpected swift_import edge: %+v", e)
	}
	if e, ok := findReflexionEdge(report.Convergences, "app-shell", "ui-desk"); !ok || !slices.Equal(e.Signals, []string{"bridge"}) {
		t.Fatalf("unexpected bridge edge: %+v", e)
	}
}

func TestCheckReflexionPythonKotlinRustAndUninstrumented(t *testing.T) {
	fsys := fstest.MapFS{
		// Python
		"py/pkg_a/main.py": &fstest.MapFile{Data: []byte(`import os
import pkg_b.util as u
from ..pkg_c import helper
def run():
    return u.calc() + helper.ok()
`)},
		"py/pkg_b/util.py":   &fstest.MapFile{Data: []byte("def calc():\n    return 1\n")},
		"py/pkg_c/helper.py": &fstest.MapFile{Data: []byte("def ok():\n    return 2\n")},
		// Kotlin
		"kt-core/src/main/kotlin/com/acme/core/Model.kt": &fstest.MapFile{Data: []byte(`package com.acme.core
data class Model(val id: String)
fun format(m: Model) = m.id
`)},
		"kt-app/src/main/kotlin/com/acme/app/App.kt": &fstest.MapFile{Data: []byte(`package com.acme.app
import kotlin.collections.List
import com.acme.core.Model
import com.acme.core.format as fmt
class App { fun run(m: Model) = fmt(m) }
`)},
		// Rust workspace
		"crates/core-lib/Cargo.toml": &fstest.MapFile{Data: []byte("[package]\nname = \"core-lib\"\nversion = \"0.1.0\"\n")},
		"crates/core-lib/src/lib.rs": &fstest.MapFile{Data: []byte("pub struct Order;\n")},
		"crates/app/Cargo.toml":      &fstest.MapFile{Data: []byte("[package]\nname = \"app\"\nversion = \"0.1.0\"\n")},
		"crates/app/src/main.rs": &fstest.MapFile{Data: []byte(`use std::collections::HashMap;
use core_lib::{Order};
fn main() { let _m: HashMap<String, Order> = HashMap::new(); }
`)},
		// Uninstrumented component (C++ has no reflexion extractor)
		"legacy/engine.cpp": &fstest.MapFile{Data: []byte("#include <iostream>\nint main() { return 0; }\n")},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "py-a", Name: "Py A", Code: []string{"py/pkg_a"}},
			{ID: "py-b", Name: "Py B", Code: []string{"py/pkg_b"}},
			{ID: "py-c", Name: "Py C", Code: []string{"py/pkg_c"}},
			{ID: "kt-core", Name: "Kt Core", Code: []string{"kt-core"}},
			{ID: "kt-app", Name: "Kt App", Code: []string{"kt-app"}},
			{ID: "rs-core", Name: "Rs Core", Code: []string{"crates/core-lib"}},
			{ID: "rs-app", Name: "Rs App", Code: []string{"crates/app"}},
			{ID: "legacy-cpp", Name: "Legacy C++", Code: []string{"legacy"}},
		},
		Relations: []Relation{
			{From: "py-a", To: "py-b", Via: "import", Label: "Python absolute import"},
			{From: "py-a", To: "py-c", Via: "import", Label: "Python relative import"},
			{From: "kt-app", To: "kt-core", Via: "import", Label: "Kotlin import"},
			{From: "rs-app", To: "rs-core", Via: "import", Label: "Rust crate use"},
			{From: "legacy-cpp", To: "py-a", Label: "Uninstrumented source component"},
			{From: "py-a", To: "legacy-cpp", Label: "Uninstrumented target component"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if !report.OK {
		t.Fatalf("expected OK=true, got divergences=%+v", report.Divergences)
	}
	wantConv := []string{"kt-app->kt-core", "py-a->py-b", "py-a->py-c", "rs-app->rs-core"}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	if e, _ := findReflexionEdge(report.Convergences, "py-a", "py-b"); !slices.Equal(e.Signals, []string{"py_import"}) {
		t.Fatalf("expected py_import, got %+v", e)
	}
	if e, _ := findReflexionEdge(report.Convergences, "kt-app", "kt-core"); !slices.Equal(e.Signals, []string{"kt_import"}) {
		t.Fatalf("expected kt_import, got %+v", e)
	}
	if e, _ := findReflexionEdge(report.Convergences, "rs-app", "rs-core"); !slices.Equal(e.Signals, []string{"rs_import"}) {
		t.Fatalf("expected rs_import, got %+v", e)
	}
	wantUninst := []string{"legacy-cpp->py-a", "py-a->legacy-cpp"}
	if got := edgeIDs(report.Uninstrumented); !slices.Equal(got, wantUninst) {
		t.Fatalf("uninstrumented = %v, want %v", got, wantUninst)
	}
	if len(report.Absences) != 0 {
		t.Fatalf("expected 0 absences (uninstrumented edges must not be absences), got %+v", report.Absences)
	}
}

func TestCheckReflexionJavaBoundaryAndJSExtensions(t *testing.T) {
	fsys := fstest.MapFS{
		"srv/src/main/java/com/acme/srv/OrderApi.java": &fstest.MapFile{Data: []byte(`package com.acme.srv;
import org.springframework.web.bind.annotation.*;
@RestController
public class OrderApi {
    @GetMapping("/api/orders")
    public String list() { return "[]"; }
}
`)},
		// Declares via:http to srv, calls /api/orders, BUT also directly imports OrderApi -> boundary divergence!
		"cli/src/main/java/com/acme/cli/Client.java": &fstest.MapFile{Data: []byte(`package com.acme.cli;
import com.acme.srv.OrderApi;
import org.springframework.web.client.RestTemplate;
public class Client {
    OrderApi leak;
    public void call(RestTemplate rt) { rt.getForObject("http://srv/api/orders", String.class); }
}
`)},
		// Plain JS + JSX through gotreesitter AST, plus minified JS bundle ignored.
		"web/app/index.jsx": &fstest.MapFile{Data: []byte(`import { fmt } from "../lib/fmt.js";
export async function load() {
  const res = await fetch("/api/orders");
  return fmt(res);
}
`)},
		"web/app/bundle.min.js": &fstest.MapFile{Data: []byte(`import { x } from "../secret/x"; fetch("/api/orders");`)},
		"web/lib/fmt.js":        &fstest.MapFile{Data: []byte("export function fmt(x) { return x; }\n")},
		"web/secret/x.js":       &fstest.MapFile{Data: []byte("export const x = 1;\n")},
	}

	arch := Architecture{
		Components: []Component{
			{ID: "srv", Name: "Server", Code: []string{"srv"}},
			{ID: "cli", Name: "Client", Code: []string{"cli"}},
			{ID: "web-app", Name: "Web App", Code: []string{"web/app"}},
			{ID: "web-lib", Name: "Web Lib", Code: []string{"web/lib"}},
			{ID: "web-secret", Name: "Web Secret", Code: []string{"web/secret"}},
		},
		Relations: []Relation{
			{From: "cli", To: "srv", Via: "http", Label: "Must stay HTTP-only"},
			{From: "web-app", To: "web-lib", Via: "import", Label: "JS import"},
			{From: "web-app", To: "srv", Via: "http", Label: "Cross-language JS -> Spring HTTP"},
		},
	}

	report, err := CheckReflexionFS(fsys, arch)
	if err != nil {
		t.Fatalf("CheckReflexionFS failed: %v", err)
	}
	if report.OK {
		t.Fatalf("expected OK=false due to cli->srv java_import boundary violation, got %+v", report)
	}
	if div, ok := findReflexionEdge(report.Divergences, "cli", "srv"); !ok || !slices.Equal(div.Signals, []string{"java_import"}) {
		t.Fatalf("expected cli->srv [java_import] divergence, got %+v", report.Divergences)
	}
	wantConv := []string{"web-app->srv", "web-app->web-lib"}
	if got := edgeIDs(report.Convergences); !slices.Equal(got, wantConv) {
		t.Fatalf("convergences = %v, want %v", got, wantConv)
	}
	if _, ok := findReflexionEdge(report.Divergences, "web-app", "web-secret"); ok {
		t.Fatalf("minified .min.js bundle must be ignored, got divergences=%+v", report.Divergences)
	}
}
