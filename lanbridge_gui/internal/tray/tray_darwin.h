#ifndef LANBRIDGE_TRAY_DARWIN_H
#define LANBRIDGE_TRAY_DARWIN_H

void lanbridgeTrayStart(const void *iconBytes, int iconLen, int autoAcceptChecked);
void lanbridgeTraySetAutoAccept(int checked);
void lanbridgeTrayStop(void);

#endif
