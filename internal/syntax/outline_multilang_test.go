package syntax

import "testing"

func TestOutlineMultiLanguageCoverageAndBraceAccuracy(t *testing.T) {
	cases := []struct {
		file string
		src  string
		want []string
	}{
		{
			file: "service.ts",
			src: `export type UserID = string;
export interface Repo {
  find(id: UserID): Promise<void>;
}
export class UserService {
  async loadUser(id: UserID) {
    return "{not a brace}";
  }
}
export const buildRouter = async (port: number) => {
  return port;
};`,
			want: []string{"UserID", "Repo", "UserService", "UserService.loadUser()", "buildRouter()"},
		},
		{
			file: "lib.rs",
			src: `pub struct Engine<T> { val: T }
impl<T> Engine<T> {
    pub async fn run(&self) {
        println!("{}");
    }
}
macro_rules! make_engine {
    () => {};
}`,
			want: []string{"Engine", "Engine", "Engine.run()", "make_engine!"},
		},
		{
			file: "engine.cpp",
			src: `namespace core {
class Worker {
public:
    void Start();
};
void Worker::Start() {
    if (true) { }
}
}`,
			want: []string{"core", "Worker", "Worker::Start()"},
		},
		{
			file: "App.java",
			src: `public final class App {
    public static void main(String[] args) {
        if (args.length > 0) {}
    }
    private String greet(String name) {
        return name;
    }
}`,
			want: []string{"App", "App.main()", "App.greet()"},
		},
		{
			file: "Service.cs",
			src: `namespace Demo.App {
public sealed record Order(int Id);
public class OrderService {
    public async Task ProcessAsync() {
        return;
    }
}
}`,
			want: []string{"Demo.App", "Order", "OrderService", "OrderService.ProcessAsync()"},
		},
		{
			file: "Router.kt",
			src: `data class Route(val path: String)
sealed class Result {
    suspend fun evaluate() {
    }
}
fun Route.normalize() {
}`,
			want: []string{"Route", "Result", "Result.evaluate()", "Route.normalize()"},
		},
		{
			file: "Store.swift",
			src: `public actor Store {
    public init() {}
    public func fetch() async {
    }
}`,
			want: []string{"Store", "Store.init()", "Store.fetch()"},
		},
		{
			file: "worker.rb",
			src: `module Billing
  class Invoice
    def calculate(amount)
      if amount > 0
        amount
      end
    end
  end
end`,
			want: []string{"Billing", "Billing.Invoice", "Billing.Invoice.calculate()"},
		},
		{
			file: "Controller.php",
			src: `<?php
namespace App\Http;
final class UserController {
    public static function index() {
        return [];
    }
}`,
			want: []string{`App\Http`, "UserController", "UserController.index()"},
		},
		{
			file: "deploy.sh",
			src: `function build_all {
  echo "building"
}
run_tests()
{
  echo "testing"
}`,
			want: []string{"build_all()", "run_tests()"},
		},
		{
			file: "nested.py",
			src: `class Outer:
	class Inner:
		def ping(self):
			return 1
def top():
	return 2`,
			want: []string{"Outer", "Outer.Inner", "Outer.Inner.ping()", "top()"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			doc := Open(tc.file, []byte(tc.src))
			if doc == nil {
				t.Fatalf("Open(%q) returned nil", tc.file)
			}
			syms, _ := doc.Outline(100)
			got := make(map[string]OutlineSymbol, len(syms))
			for _, s := range syms {
				got[s.Name] = s
			}
			for _, w := range tc.want {
				if _, ok := got[w]; !ok {
					t.Fatalf("missing symbol %q in %s; got %+v", w, tc.file, syms)
				}
			}
			// Verify braceless TS type alias does NOT swallow subsequent class block.
			if tc.file == "service.ts" {
				if s := got["UserID"]; s.EndLine != 0 {
					t.Fatalf("braceless type UserID EndLine = %d, want 0", s.EndLine)
				}
			}
			// Verify Ruby method EndLine stops at its own end (line 6), not module end (line 8).
			if tc.file == "worker.rb" {
				if s := got["Billing.Invoice.calculate()"]; s.StartLine != 2 || s.EndLine != 6 {
					t.Fatalf("Ruby calculate() bounds = %d..%d, want 2..6", s.StartLine, s.EndLine)
				}
			}
		})
	}
}

func TestOutlineRustLifetimesGenericImplAndCppDigitSeparators(t *testing.T) {
	rustSrc := `pub fn borrow<'a>(x: &'a str, y: &'static str) -> &'a str {
    let brace = '{';
    let _ = (brace, y);
    x
}

impl<T: Clone> std::convert::From<Vec<T>> for Wrapper<T> where T: std::fmt::Debug {
    pub fn from_vec(v: Vec<T>) -> Self {
        let _ = v;
        todo!()
    }
}`
	rdoc := Open("lifetimes.rs", []byte(rustSrc))
	rsyms, _ := rdoc.Outline(100)
	byName := make(map[string]OutlineSymbol, len(rsyms))
	for _, s := range rsyms {
		byName[s.Name] = s
	}
	if s, ok := byName["borrow()"]; !ok || s.StartLine != 0 || s.EndLine != 4 {
		t.Fatalf("Rust borrow() with lifetimes/char literal bounds = %+v (ok=%v), want 0..4; all=%+v", s, ok, rsyms)
	}
	if s, ok := byName["Wrapper"]; !ok || s.Kind != "impl" || s.StartLine != 6 || s.EndLine != 11 {
		t.Fatalf("Rust generic trait impl Wrapper bounds = %+v (ok=%v), want impl 6..11; all=%+v", s, ok, rsyms)
	}
	if s, ok := byName["Wrapper.from_vec()"]; !ok || s.StartLine != 7 || s.EndLine != 10 {
		t.Fatalf("Rust Wrapper.from_vec() bounds = %+v (ok=%v), want 7..10; all=%+v", s, ok, rsyms)
	}

	cppSrc := `class Counter {
public:
    int compute() {
        int big = 1'000'000;
        int hex = 0xDE'AD;
        return big + hex;
    }
};`
	cdoc := Open("counter.cpp", []byte(cppSrc))
	csyms, _ := cdoc.Outline(100)
	cByName := make(map[string]OutlineSymbol, len(csyms))
	for _, s := range csyms {
		cByName[s.Name] = s
	}
	if s, ok := cByName["Counter"]; !ok || s.StartLine != 0 || s.EndLine != 7 {
		t.Fatalf("C++ Counter bounds = %+v (ok=%v), want 0..7; all=%+v", s, ok, csyms)
	}
	if s, ok := cByName["Counter.compute()"]; !ok || s.StartLine != 2 || s.EndLine != 6 {
		t.Fatalf("C++ compute() with digit separators bounds = %+v (ok=%v), want 2..6; all=%+v", s, ok, csyms)
	}
}
