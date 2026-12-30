//go:build desktop && cgo && darwin && arm64

#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#import <CoreGraphics/CoreGraphics.h>
#include "guest_webkit.h"

int bs_idle(void) {
    double seconds = CGEventSourceSecondsSinceLastEventType(kCGEventSourceStateCombinedSessionState,
                                                            kCGAnyInputEventType);
    return seconds < 0 ? -1 : (int)MIN(seconds * 1000, INT_MAX);
}

// Unlike the Expo view this child has no Wails configuration, custom URL
// scheme, message handler or application user scripts.
@interface BSGuest : WKWebView <WKNavigationDelegate, WKUIDelegate>
@property(nonatomic) uintptr_t tab;
@end

@implementation BSGuest
- (void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action
 decisionHandler:(void (^)(WKNavigationActionPolicy))reply {
    BOOL ok = self.tab && action.targetFrame.isMainFrame &&
              bsAllowed(self.tab, (char *)action.request.URL.absoluteString.UTF8String);
    if (@available(macOS 11.3, *)) ok = ok && !action.shouldPerformDownload;
    reply(ok ? WKNavigationActionPolicyAllow : WKNavigationActionPolicyCancel);
}
- (void)webView:(WKWebView *)view decidePolicyForNavigationResponse:(WKNavigationResponse *)response
 decisionHandler:(void (^)(WKNavigationResponsePolicy))reply {
    BOOL ok = self.tab && response.isForMainFrame && response.canShowMIMEType &&
              bsAllowed(self.tab, (char *)response.response.URL.absoluteString.UTF8String);
    reply(ok ? WKNavigationResponsePolicyAllow : WKNavigationResponsePolicyCancel);
}
- (void)webView:(WKWebView *)view didReceiveAuthenticationChallenge:(NSURLAuthenticationChallenge *)challenge
 completionHandler:(void (^)(NSURLSessionAuthChallengeDisposition, NSURLCredential *))reply {
    BOOL tls = [challenge.protectionSpace.authenticationMethod isEqualToString:NSURLAuthenticationMethodServerTrust];
    reply(tls ? NSURLSessionAuthChallengePerformDefaultHandling : NSURLSessionAuthChallengeCancelAuthenticationChallenge, nil);
}
- (void)webView:(WKWebView *)view requestMediaCapturePermissionForOrigin:(WKSecurityOrigin *)origin
 initiatedByFrame:(WKFrameInfo *)frame type:(WKMediaCaptureType)type
 decisionHandler:(void (^)(WKPermissionDecision))reply API_AVAILABLE(macos(12.0)) {
    reply(WKPermissionDecisionDeny);
}
- (void)webView:(WKWebView *)view didStartProvisionalNavigation:(WKNavigation *)nav {
    if (self.tab) bsEvent(self.tab, "did-start-loading", NULL, 0, 0);
}
- (void)webView:(WKWebView *)view didCommitNavigation:(WKNavigation *)nav {
    if (self.tab) bsEvent(self.tab, "did-navigate", (char *)self.URL.absoluteString.UTF8String,
                          self.canGoBack, self.canGoForward);
}
- (void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)nav {
    if (!self.tab) return;
    bsEvent(self.tab, "page-title-updated", (char *)self.title.UTF8String, 0, 0);
    bsEvent(self.tab, "dom-ready", NULL, 0, 0);
    bsEvent(self.tab, "did-stop-loading", (char *)self.URL.absoluteString.UTF8String,
            self.canGoBack, self.canGoForward);
}
- (void)webView:(WKWebView *)view didFailNavigation:(WKNavigation *)nav withError:(NSError *)error {
    if (self.tab) bsEvent(self.tab, "did-fail-load", NULL, 0, 0);
}
- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(WKNavigation *)nav withError:(NSError *)error {
    [self webView:view didFailNavigation:nav withError:error];
}
- (void)webViewWebContentProcessDidTerminate:(WKWebView *)view {
    if (self.tab) bsEvent(self.tab, "did-fail-load", NULL, 0, 0);
}
- (BOOL)performKeyEquivalent:(NSEvent *)event {
    if (self.tab && (event.modifierFlags & NSEventModifierFlagCommand)) {
        NSString *key = event.charactersIgnoringModifiers.lowercaseString;
        if ([key isEqualToString:@"r"]) { [self reload]; return YES; }
        if ([key isEqualToString:@"l"] || [key isEqualToString:@"t"]) {
            [self.window makeFirstResponder:self.superview];
            bsEvent(self.tab, "guest-shortcut", [key isEqualToString:@"l"] ? "focus-url" : "new-tab", 0, 0);
            return YES;
        }
    }
    return [super performKeyEquivalent:event];
}
@end

void *bs_open(void *parent, const char *directory, uintptr_t tab) {
    NSView *content = [(NSWindow *)parent contentView];
    if (!content) return NULL;
    NSString *key = [NSString stringWithUTF8String:directory];
    WKWebsiteDataStore *store;
    if (@available(macOS 14.0, *)) {
        NSUUID *uuid = [[[NSUUID alloc] initWithUUIDString:key] autorelease];
        if (!uuid) return NULL;
        store = [WKWebsiteDataStore dataStoreForIdentifier:uuid];
    } else {
        static NSMapTable *stores;
        if (!stores) stores = [[NSMapTable strongToWeakObjectsMapTable] retain];
        store = [stores objectForKey:key];
        if (!store) {
            store = [WKWebsiteDataStore nonPersistentDataStore];
            [stores setObject:store forKey:key];
        }
    }
    WKWebViewConfiguration *config = [[WKWebViewConfiguration alloc] init];
    config.websiteDataStore = store;
    config.preferences.javaScriptCanOpenWindowsAutomatically = NO;
    // Give owned local fixtures a restrictive document policy before their scripts run.
    NSString *policy = @"default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; frame-src 'none'; object-src 'none'; base-uri 'none'; form-action 'self'";
    NSString *source = [NSString stringWithFormat:@"(()=>{const m=document.createElement('meta');m.httpEquiv='Content-Security-Policy';m.content=\"%@\";(document.head||document.documentElement).prepend(m)})()",policy];
    WKUserScript *restriction = [[WKUserScript alloc] initWithSource:source
        injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES];
    [config.userContentController addUserScript:restriction];
    [restriction release];
    BSGuest *page = [[BSGuest alloc] initWithFrame:NSZeroRect configuration:config];
    [config release];
    page.tab = tab;
    page.navigationDelegate = page;
    page.UIDelegate = page;
    page.hidden = YES;
    page.autoresizingMask = NSViewMinYMargin;
    [content addSubview:page positioned:NSWindowAbove relativeTo:nil];
    return page;
}
void bs_close(void *p) {
    BSGuest *view = p;
    view.tab = 0;
    view.navigationDelegate = nil;
    view.UIDelegate = nil;
    [view stopLoading];
    [view removeFromSuperview];
    [view release];
}
void bs_bounds(void *p, int x, int y, int w, int h) {
    BSGuest *view = p;
    view.hidden = w <= 0 || h <= 0;
    if (!view.hidden) view.frame = NSMakeRect(x, view.superview.isFlipped ? y : NSHeight(view.superview.bounds)-y-h, w, h);
}
void bs_navigate(void *p, const char *url) {
    NSURL *target = [NSURL URLWithString:[NSString stringWithUTF8String:url]];
    if (target) [(BSGuest *)p loadRequest:[NSURLRequest requestWithURL:target]];
}
const char *bs_current(void *p) {
    BSGuest *view = p;
    if (view.loading || view.hidden || !view.window.isKeyWindow) return NULL;
    return view.URL.absoluteString.UTF8String;
}
int bs_action(void *p, const char *action) {
    BSGuest *view = p;
    if (!strcmp(action, "focus")) return [view.window makeFirstResponder:view];
    if (!strcmp(action, "back")) [view goBack];
    else if (!strcmp(action, "forward")) [view goForward];
    else if (!strcmp(action, "reload")) [view reload];
    else if (!strcmp(action, "stop")) [view stopLoading];
    else if (!strcmp(action, "devtools")) {
        if (@available(macOS 13.3, *)) view.inspectable = YES;
        else return 0;
    } else return 0;
    return 1;
}
void bs_evaluate(void *p, const char *script, uintptr_t request) {
    if (@available(macOS 11.0, *)) {
        [(BSGuest *)p evaluateJavaScript:[NSString stringWithUTF8String:script] inFrame:nil
          inContentWorld:[WKContentWorld worldWithName:@"BySpaceTest"]
          completionHandler:^(id value, NSError *error) {
            bsResult(request, !error && [value isKindOfClass:[NSString class]] ? (char *)[value UTF8String] : NULL);
        }];
    } else bsResult(request, NULL);
}
void bs_capture(void *p, uintptr_t request) {
    [(BSGuest *)p takeSnapshotWithConfiguration:nil completionHandler:^(NSImage *image, NSError *error) {
        NSBitmapImageRep *bitmap = image ? [NSBitmapImageRep imageRepWithData:image.TIFFRepresentation] : nil;
        NSData *png = [bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
        bsResult(request, (char *)[png base64EncodedStringWithOptions:0].UTF8String);
    }];
}

void bs_set_badge(long long count) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSApp.dockTile.badgeLabel = count > 0 ? [NSString stringWithFormat:@"%lld", count] : nil;
    });
}

extern void bsStoreCleared(uintptr_t request, int success);
void bs_clear_store(const char *identifier, uintptr_t request) {
    if (@available(macOS 14.0, *)) {
        NSUUID *uuid = [[[NSUUID alloc] initWithUUIDString:[NSString stringWithUTF8String:identifier]] autorelease];
        if (!uuid) { bsStoreCleared(request, 0); return; }
        [WKWebsiteDataStore fetchAllDataStoreIdentifiers:^(NSArray<NSUUID *> *identifiers) {
            if (![identifiers containsObject:uuid]) { bsStoreCleared(request, 1); return; }
            [WKWebsiteDataStore removeDataStoreForIdentifier:uuid completionHandler:^(NSError *error) {
                bsStoreCleared(request, error == nil);
            }];
        }];
    } else bsStoreCleared(request, 1);
}
