#!/usr/bin/env python3
"""Carry Miren's loopback UDP datagrams over one restricted SSH channel."""
import os
import selectors
import socket
import struct
import sys

# Client and server run on separate hosts. The server never accepts a target
# from the client. QUIC connection IDs allow a new client port per connection.
server = sys.argv[1:] == ['server']
target = ('127.0.0.1', 8443)
sel = selectors.DefaultSelector()
sel.register(0, selectors.EVENT_READ)
peers = {}
frame = struct.Struct('!HH')
buf = bytearray()
if not server:
    listener = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    listener.bind(target)
    sel.register(listener, selectors.EVENT_READ)
while True:
    events = sel.select(600)
    if not events:
        break
    for key, _ in events:
        if key.fd:
            msg, addr = key.fileobj.recvfrom(65535)
            port = key.data if server else addr[1]
            sys.stdout.buffer.write(frame.pack(port, len(msg)) + msg)
            sys.stdout.buffer.flush()
            continue
        data = os.read(0, 65536)
        if not data:
            sys.exit(0)
        buf.extend(data)
        while len(buf) >= frame.size:
            port, size = frame.unpack_from(buf)
            if len(buf) < size + frame.size:
                break
            msg = bytes(buf[frame.size:frame.size + size])
            del buf[:frame.size + size]
            if server:
                if port not in peers:
                    if len(peers) >= 64:
                        sys.exit('Too many connections')
                    sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                    sock.connect(target)
                    peers[port] = sock
                    sel.register(sock, selectors.EVENT_READ, port)
                peers[port].send(msg)
            else:
                listener.sendto(msg, ('127.0.0.1', port))
