//go:build darwin

#import <Cocoa/Cocoa.h>
#include "tray_darwin.h"

extern void lanbridgeTrayActionCallback(int action);

@interface LANBridgeTrayController : NSObject
@property (nonatomic, strong) NSStatusItem *statusItem;
@property (nonatomic, strong) NSMenuItem *autoAcceptItem;
- (void)onMenuItemClicked:(id)sender;
@end

@implementation LANBridgeTrayController
- (void)onMenuItemClicked:(id)sender {
    if (![sender isKindOfClass:[NSMenuItem class]]) {
        return;
    }
    NSInteger tag = [(NSMenuItem *)sender tag];
    lanbridgeTrayActionCallback((int)tag);
}
@end

static __strong LANBridgeTrayController *gTrayController = nil;

static NSMenuItem *makeMenuItem(NSString *title, NSInteger tag, id target) {
    NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title
                                                  action:@selector(onMenuItemClicked:)
                                           keyEquivalent:@""];
    [item setTag:tag];
    [item setTarget:target];
    return item;
}

void lanbridgeTrayStart(const void *iconBytes, int iconLen, int autoAcceptChecked) {
    NSData *iconData = nil;
    if (iconBytes != NULL && iconLen > 0) {
        iconData = [NSData dataWithBytes:iconBytes length:(NSUInteger)iconLen];
    }

    dispatch_async(dispatch_get_main_queue(), ^{
        if (gTrayController != nil) {
            return;
        }

        LANBridgeTrayController *controller = [[LANBridgeTrayController alloc] init];
        NSStatusItem *statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
        NSStatusBarButton *button = [statusItem button];
        if (button != nil) {
            if (iconData != nil) {
                NSImage *image = [[NSImage alloc] initWithData:iconData];
                if (image != nil) {
                    [image setTemplate:YES];
                    [image setSize:NSMakeSize(18, 18)];
                    [button setImage:image];
                }
            } else {
                [button setTitle:@"LB"];
            }
            [button setToolTip:@"LANBridge - 局域网文件与剪贴板传输"];
        }

        NSMenu *menu = [[NSMenu alloc] initWithTitle:@"LANBridge"];
        [menu addItem:makeMenuItem(@"显示主窗口", 1, controller)];
        [menu addItem:makeMenuItem(@"隐藏到托盘", 2, controller)];
        [menu addItem:makeMenuItem(@"打开保存目录", 3, controller)];
        [menu addItem:makeMenuItem(@"刷新局域网设备", 4, controller)];
        [menu addItem:[NSMenuItem separatorItem]];

        NSMenuItem *autoAcceptItem = makeMenuItem(@"自动接收文件", 5, controller);
        [autoAcceptItem setState:(autoAcceptChecked ? NSControlStateValueOn : NSControlStateValueOff)];
        controller.autoAcceptItem = autoAcceptItem;
        [menu addItem:autoAcceptItem];

        [menu addItem:[NSMenuItem separatorItem]];
        [menu addItem:makeMenuItem(@"退出 LANBridge", 6, controller)];

        [statusItem setMenu:menu];
        controller.statusItem = statusItem;
        gTrayController = controller;
    });
}

void lanbridgeTraySetAutoAccept(int checked) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gTrayController == nil || gTrayController.autoAcceptItem == nil) {
            return;
        }
        [gTrayController.autoAcceptItem setState:(checked ? NSControlStateValueOn : NSControlStateValueOff)];
    });
}

void lanbridgeTrayStop(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (gTrayController == nil) {
            return;
        }
        if (gTrayController.statusItem != nil) {
            [[NSStatusBar systemStatusBar] removeStatusItem:gTrayController.statusItem];
            gTrayController.statusItem = nil;
        }
        gTrayController.autoAcceptItem = nil;
        gTrayController = nil;
    });
}
