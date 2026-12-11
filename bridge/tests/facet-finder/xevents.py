"""Inject only test X11 device events into an owned Xvfb display (not terminal bytes)."""
import ctypes as C, os, re, subprocess, time
class XEvents:
    def __init__(self, env, title):
        self.env=env
        self.x=C.CDLL("libX11.so.6"); self.t=C.CDLL("libXtst.so.6")
        self.x.XOpenDisplay.argtypes=[C.c_char_p]; self.x.XOpenDisplay.restype=C.c_void_p
        self.x.XStringToKeysym.argtypes=[C.c_char_p];self.x.XStringToKeysym.restype=C.c_ulong
        self.x.XKeysymToKeycode.argtypes=[C.c_void_p,C.c_ulong];self.x.XKeysymToKeycode.restype=C.c_uint
        self.x.XSetInputFocus.argtypes=[C.c_void_p,C.c_ulong,C.c_int,C.c_long]
        self.x.XSync.argtypes=[C.c_void_p,C.c_int]
        self.t.XTestFakeMotionEvent.argtypes=[C.c_void_p,C.c_int,C.c_int,C.c_int,C.c_ulong]
        self.t.XTestFakeButtonEvent.argtypes=[C.c_void_p,C.c_uint,C.c_int,C.c_ulong]
        self.t.XTestFakeKeyEvent.argtypes=[C.c_void_p,C.c_uint,C.c_int,C.c_ulong]
        self.d=self.x.XOpenDisplay(env["DISPLAY"].encode());assert self.d
        for _ in range(40):
            p=subprocess.run(["xwininfo","-name",title],env=env,text=True,capture_output=True)
            if p.returncode==0:break
            time.sleep(.10)
        g=p.stdout
        self.win=int(re.search(r"Window id: (0x[0-9a-fA-F]+)",g)[1],16)
        self.x.XSetInputFocus(self.d,self.win,1,0);self.x.XSync(self.d,0)
        self.x0,self.y0=map(int,[re.search(fr"Absolute upper-left {axis}:\s+(\d+)",g)[1] for axis in "XY"])
        self.w,self.h=map(int,[re.search(fr"{key}:\s+(\d+)",g)[1] for key in ("Width","Height")])
    def _syn(self): self.x.XSync(self.d,0);time.sleep(.08)
    def _key(self,k,down):
        c=self.x.XKeysymToKeycode(self.d,self.x.XStringToKeysym(k.encode()))
        assert c, k
        self.t.XTestFakeKeyEvent(self.d,c,down,0);self._syn()
    def key(self,key,mod=None):
        if mod:self._key(mod,1)
        self._key(key,1);self._key(key,0)
        if mod:self._key(mod,0)
    def move(self,x,y):
        self.t.XTestFakeMotionEvent(self.d,-1,x,y,0);self._syn()
    def cell(self,col,row,width,height):
        self.move(self.x0+int((col+.5)*self.w/width),self.y0+int((row+.5)*self.h/height))
    def click(self,mod=None):
        if mod:self._key(mod,1)
        self.t.XTestFakeButtonEvent(self.d,1,1,0);self._syn()
        self.t.XTestFakeButtonEvent(self.d,1,0,0);self._syn()
        if mod:self._key(mod,0)
    def press(self, mod=None):
        if mod: self._key(mod,1)
        self.t.XTestFakeButtonEvent(self.d,1,1,0);self._syn()
    def release(self, mod=None):
        self.t.XTestFakeButtonEvent(self.d,1,0,0);self._syn()
        if mod: self._key(mod,0)
    def focus(self,on):
        self.x.XDefaultRootWindow.argtypes=[C.c_void_p];self.x.XDefaultRootWindow.restype=C.c_ulong
        self.x.XSetInputFocus(self.d,self.win if on else self.x.XDefaultRootWindow(self.d),1,0);self._syn()
    def wheel(self,up=False):
        for down in (1,0):
            self.t.XTestFakeButtonEvent(self.d,4 if up else 5,down,0);self._syn()
