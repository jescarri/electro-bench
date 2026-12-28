import sys,os
def load(f):
    L=[l.split(",") for l in open(f) if l[0] not in "#t"]
    t=[float(a)*1e3 for a,_ in L]; v=[float(b) for _,b in L]
    return t,[sorted(v[max(0,i-2):i+3])[len(v[max(0,i-2):i+3])//2] for i in range(len(v))]
bad=0
def ck(n,ok,d):
    global bad; bad+=not ok; print("PASS" if ok else "FAIL",n,d)
for n in ("firmware","bootloader"):
    print("==",n)
    t,en=load(n+"-c1.csv"); _,io=load(n+"-c2.csv"); _,dtr=load(n+"-c3.csv"); _,rts=load(n+"-c4.csv")
    N=len(t); W=lambda v,a,b:[v[i] for i in range(N) if a<=t[i]<=b]
    X=lambda v,l,up:[round(t[i],2) for i in range(1,N) if ((v[i-1]<l<=v[i]) if up else (v[i-1]>=l>v[i]))]
    print("RTS fall/rise",X(rts,1.65,0),X(rts,1.65,1),"DTR fall/rise",X(dtr,1.65,0),X(dtr,1.65,1))
    ck("RTS low before release",max(W(rts,-90,-2))<.5,max(W(rts,-90,-2)))
    ck("idle EN, IO0 high",min(W(en,-135,-105)+W(io,-135,-105))>2.5,(min(W(en,-135,-105)),min(W(io,-135,-105))))
    ck("N1 EN <0.6 in reset",max(W(en,-90,0))<.6,max(W(en,-90,0)))
    r=[x for x in X(en,.6,1) if x>=0]; h=r[0] if r else None
    ck("R2 EN hold 1..25 ms",h is not None and 1<=h<=25,h)
    if n=="firmware": ck("IO0 stays high",min(io)>2.5,min(io))
    elif h is not None:
        q=[x for x in X(en,2.5,1) if x>=h]
        ck("N2 IO0 <0.8 through EN rise",bool(q) and max(W(io,h-.2,q[0]+1))<.8,(q[:1],max(W(io,h-.2,q[0]+1)) if q else None))
        print("IO0 fall/rise",X(io,.8,0),X(io,.8,1))
sys.exit(bad>0)
