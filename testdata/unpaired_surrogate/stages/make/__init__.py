def main(args, outs):
    outs.name = b"caf\xe9.txt".decode("utf-8", "surrogateescape")
