//! drive-atlas-window: Drive Atlas in a window of its own. The pages and the
//! API are handed straight to the built-in server code (no network port).
//! Without a usable web view (an old Linux without WebKitGTK 4.1) it exits
//! with an error and `drive-atlas gui` uses the browser instead.
#![cfg_attr(windows, windows_subsystem = "windows")]

use std::collections::HashMap;
use std::sync::Arc;

use atlas::catalog::{default_home, Store};
use atlas::web::{self, http as h, Server};
use tao::event::{Event, WindowEvent};
use tao::event_loop::{ControlFlow, EventLoop};
use tao::window::WindowBuilder;
use wry::{NewWindowResponse, WebViewBuilder};

const SCHEME: &str = "atlas";

fn start_url() -> &'static str {
    if cfg!(windows) {
        "http://atlas.localhost/"
    } else {
        "atlas://localhost/"
    }
}

fn ours(url: &str) -> bool {
    url.starts_with("atlas://") || url.starts_with("http://atlas.localhost") || url.starts_with("about:")
}

fn to_request(r: &wry::http::Request<Vec<u8>>) -> h::Request {
    let headers: HashMap<String, String> =
        r.headers().iter().map(|(k, v)| (k.as_str().to_ascii_lowercase(), v.to_str().unwrap_or("").to_string())).collect();
    h::Request {
        method: r.method().as_str().to_string(),
        path: h::url_decode(r.uri().path()),
        query: h::parse_query(r.uri().query().unwrap_or("")),
        headers,
        body: r.body().clone(),
    }
}

fn from_response(res: h::Response) -> wry::http::Response<Vec<u8>> {
    let mut b = wry::http::Response::builder().status(res.status);
    for (k, v) in &res.headers {
        b = b.header(k.as_str(), v.as_str());
    }
    b.body(res.body).unwrap_or_else(|_| wry::http::Response::new(Vec::new()))
}

/// The app's icon, for the title bar and the task bar.
fn icon() -> Option<tao::window::Icon> {
    let im = image::load_from_memory(include_bytes!("../../packaging/drive-atlas.png")).ok()?.to_rgba8();
    let (w, h) = im.dimensions();
    tao::window::Icon::from_rgba(im.into_raw(), w, h).ok()
}

fn report(msg: &str) {
    eprintln!("Drive Atlas: {msg}");
}

fn main() {
    if let Err(e) = run() {
        report(&e.to_string());
        std::process::exit(1);
    }
}

fn run() -> anyhow::Result<()> {
    let store = Arc::new(Store::open(default_home()?)?);
    let opt = web::Options { embedded: true, quiet: true, version: env!("CARGO_PKG_VERSION").into(), ..Default::default() };
    let server: Arc<Server> = Server::new(store, opt, String::new());

    let event_loop = EventLoop::new();
    let window = WindowBuilder::new()
        .with_title("Drive Atlas")
        .with_window_icon(icon())
        .with_inner_size(tao::dpi::LogicalSize::new(1400.0, 900.0))
        .build(&event_loop)?;

    let srv = server.clone();
    let builder = WebViewBuilder::new()
        .with_asynchronous_custom_protocol(SCHEME.into(), move |_id, request, responder| {
            let srv = srv.clone();
            // Off the window's thread: scans, checks and searches can take a while.
            std::thread::spawn(move || {
                let req = to_request(&request);
                if std::env::var_os("DRIVE_ATLAS_DEBUG").is_some() {
                    eprintln!("{} {} body {} bytes", req.method, req.path, req.body.len());
                }
                let mut res = srv.handle(&req);
                if req.method == "HEAD" {
                    res.body.clear();
                }
                responder.respond(from_response(res));
            });
        })
        .with_navigation_handler(|url| {
            if ours(&url) {
                return true;
            }
            if url.starts_with("http://") || url.starts_with("https://") {
                let _ = atlas::opener::open_url(&url);
            }
            false
        })
        .with_new_window_req_handler(|url, _| {
            if url.starts_with("http://") || url.starts_with("https://") {
                let _ = atlas::opener::open_url(&url);
            }
            NewWindowResponse::Deny
        })
        .with_url(start_url());

    #[cfg(any(windows, target_os = "macos"))]
    let _webview = builder.build(&window)?;
    #[cfg(not(any(windows, target_os = "macos")))]
    let _webview = {
        use tao::platform::unix::WindowExtUnix;
        use wry::WebViewBuilderExtUnix;
        let vbox = window.default_vbox().ok_or_else(|| anyhow::anyhow!("no GTK window"))?;
        builder.build_gtk(vbox)?
    };

    event_loop.run(move |event, _, control_flow| {
        *control_flow = ControlFlow::Wait;
        if let Event::WindowEvent { event: WindowEvent::CloseRequested, .. } = event {
            *control_flow = ControlFlow::Exit;
        }
    });
}
