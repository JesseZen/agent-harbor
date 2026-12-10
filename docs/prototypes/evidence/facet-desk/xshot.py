"""Read pixels from our private xterm window on CNB's disposable Xvfb (no mock rendering)."""
import ctypes as C, os,struct,sys,zlib
X=C.CDLL("libX11.so.6"); pp=C.c_void_p;ui=C.c_ulong
X.XOpenDisplay.argtypes=[C.c_char_p];X.XOpenDisplay.restype=pp
X.XGetImage.argtypes=[pp,ui,C.c_int,C.c_int,C.c_uint,C.c_uint,ui,C.c_int];X.XGetImage.restype=pp
X.XDestroyImage.argtypes=[pp];X.XCloseDisplay.argtypes=[pp]
class Im(C.Structure):
 _fields_=[('w',C.c_int),('h',C.c_int),('xoffset',C.c_int),('format',C.c_int),('data',pp),('byte_order',C.c_int),('unit',C.c_int),('bit_order',C.c_int),('pad',C.c_int),('depth',C.c_int),('stride',C.c_int),('bpp',C.c_int),('red',ui),('green',ui),('blue',ui)]
wid=int(sys.argv[1],16);w,h=map(int,sys.argv[2:4]);d=X.XOpenDisplay(os.environ['DISPLAY'].encode());assert d
p=X.XGetImage(d,wid,0,0,w,h,0xffffffff,2);assert p;im=C.cast(p,C.POINTER(Im)).contents;assert im.bpp==32 and im.byte_order==0 and (im.red,im.green,im.blue)==(0xff0000,0xff00,0xff)
raw=C.string_at(im.data,im.stride*im.h); rows=[]
for y in range(im.h):
 v=raw[y*im.stride:y*im.stride+4*im.w];out=bytearray(im.w*3);out[0::3]=v[2::4];out[1::3]=v[1::4];out[2::3]=v[0::4];rows.append(b'\x00'+out)
def chunk(name,data):
 return struct.pack('>I',len(data))+name+data+struct.pack('>I',zlib.crc32(name+data)&0xffffffff)
open(sys.argv[4],'wb').write(b'\x89PNG\r\n\x1a\n'+chunk(b'IHDR',struct.pack('>IIBBBBB',w,h,8,2,0,0,0))+chunk(b'IDAT',zlib.compress(b''.join(rows),6))+chunk(b'IEND',b''))
X.XDestroyImage(p);X.XCloseDisplay(d)

